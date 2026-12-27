package report

import (
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/HarnageaGabriel/varco/internal/model"
	"github.com/HarnageaGabriel/varco/internal/redact"
)

// junitMessageLimit caps the message attribute of a failure, error or skipped
// element. The full text stays in the element body.
const junitMessageLimit = 200

// junitNameLimit caps suite and testcase names, and each difference value
// shown in a failure or system-out body.
const (
	junitNameLimit  = 512
	junitValueLimit = 2048
)

// junitSkippedReasons are the probe errors that mark a case as skipped rather
// than executed (internal/engine/run.go).
var junitSkippedReasons = map[string]bool{"cancelled": true, "budget": true}

// RunJUnit writes the run report as the Jenkins/Ant JUnit XML flavour: one
// <testsuites> root, one <testsuite> per host sorted by host name, and one
// <testcase> per case. Every value is redacted and control-escaped like the
// table output (ADR 0006), then XML-escaped, so a hostile server or manifest
// cannot inject markup or illegal XML characters. The output carries no
// timestamps or hostnames and uses a fixed time="0", so it is deterministic.
func RunJUnit(w io.Writer, report model.RunReport, options Options) error {
	var out strings.Builder
	out.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	suites := junitSuites(report.Cases)
	total := junitCounts{}
	for _, suite := range suites {
		total.add(suite.counts())
	}
	if len(suites) == 0 {
		fmt.Fprintf(&out, "<testsuites name=\"varco\" tests=\"0\" failures=\"0\" errors=\"0\" skipped=\"0\" time=\"0\"/>\n")
		_, err := io.WriteString(w, out.String())
		return err
	}
	fmt.Fprintf(&out, "<testsuites name=\"varco\"%s>\n", total.attrs())
	for _, suite := range suites {
		writeJUnitSuite(&out, suite, options)
	}
	out.WriteString("</testsuites>\n")
	_, err := io.WriteString(w, out.String())
	return err
}

// junitSuite holds the cases of one host and their counts.
type junitSuite struct {
	host  string
	cases []model.Evaluation
}

// junitCounts are the tests/failures/errors/skipped counts of a suite or root.
type junitCounts struct {
	tests    int
	failures int
	errors   int
	skipped  int
}

func (c *junitCounts) add(other junitCounts) {
	c.tests += other.tests
	c.failures += other.failures
	c.errors += other.errors
	c.skipped += other.skipped
}

func (c junitCounts) attrs() string {
	return fmt.Sprintf(" tests=\"%d\" failures=\"%d\" errors=\"%d\" skipped=\"%d\" time=\"0\"",
		c.tests, c.failures, c.errors, c.skipped)
}

func (s junitSuite) counts() junitCounts {
	var counts junitCounts
	for _, evaluation := range s.cases {
		counts.tests++
		switch {
		case junitSkipped(evaluation):
			counts.skipped++
		case evaluation.Outcome == model.OutcomeDifferent:
			counts.failures++
		case evaluation.Outcome == model.OutcomeInconclusive:
			counts.errors++
		}
	}
	return counts
}

// junitSuites groups the cases by escaped host text and sorts the hosts,
// keeping the case order the report already has.
func junitSuites(cases []model.Evaluation) []junitSuite {
	index := make(map[string]int, len(cases))
	suites := make([]junitSuite, 0, len(cases))
	for _, evaluation := range cases {
		host := junitSafe(evaluation.Host)
		position, ok := index[host]
		if !ok {
			position = len(suites)
			index[host] = position
			suites = append(suites, junitSuite{host: host})
		}
		suites[position].cases = append(suites[position].cases, evaluation)
	}
	sort.Slice(suites, func(i, j int) bool { return suites[i].host < suites[j].host })
	return suites
}

func writeJUnitSuite(out *strings.Builder, suite junitSuite, options Options) {
	host := junitAttr(junitCapText(suite.host, junitNameLimit))
	fmt.Fprintf(out, "  <testsuite name=\"%s\"%s>\n", host, suite.counts().attrs())
	names := junitCaseNames(suite.cases)
	for index, evaluation := range suite.cases {
		writeJUnitCase(out, host, names[index], evaluation, options)
	}
	out.WriteString("  </testsuite>\n")
}

// junitTestName is the testcase name: "METHOD path [family]".
func junitTestName(evaluation model.Evaluation) string {
	return fmt.Sprintf("%s %s [%s]", evaluation.Method, evaluation.Path, evaluation.Family)
}

// junitCaseNames keeps unique names in the plain "METHOD path [family]" form
// and appends the case id to every member of a colliding group, with #2, #3
// for repeated ids in report order.
func junitCaseNames(cases []model.Evaluation) []string {
	names := make([]string, len(cases))
	counts := make(map[string]int, len(cases))
	for index, evaluation := range cases {
		names[index] = junitCapText(junitTestName(evaluation), junitNameLimit)
		counts[names[index]]++
	}
	occurrences := make(map[string]int, len(cases))
	for index, evaluation := range cases {
		name := names[index]
		if counts[name] == 1 {
			continue
		}
		key := name + "\x00" + evaluation.CaseID
		occurrences[key]++
		suffix := " (" + evaluation.CaseID + ")"
		if occurrences[key] > 1 {
			suffix += fmt.Sprintf("#%d", occurrences[key])
		}
		names[index] = junitCapWithSuffix(name, suffix, junitNameLimit)
	}
	return names
}

func writeJUnitCase(out *strings.Builder, classname, name string, evaluation model.Evaluation, options Options) {
	fmt.Fprintf(out, "    <testcase classname=\"%s\" name=\"%s\" time=\"0\"",
		classname, junitAttr(name))
	switch {
	case junitSkipped(evaluation):
		fmt.Fprintf(out, ">\n      <skipped message=\"%s\"/>\n    </testcase>\n",
			junitMessageAttr(evaluation.Error))
		return
	case evaluation.Outcome == model.OutcomeDifferent:
		out.WriteString(">\n")
		writeJUnitFailure(out, evaluation, options)
	case evaluation.Outcome == model.OutcomeInconclusive:
		reason := junitReason(evaluation, options)
		fmt.Fprintf(out, ">\n      <error message=\"%s\" type=\"INCONCLUSIVE\">%s</error>\n",
			junitMessageAttr(reason), junitText(reason))
	default:
		if !hasJUnitSystemOut(evaluation) {
			out.WriteString("/>\n")
			return
		}
		out.WriteString(">\n")
	}
	if hasJUnitSystemOut(evaluation) {
		fmt.Fprintf(out, "      <system-out>%s</system-out>\n", junitTextLines(junitSystemOut(evaluation, options)))
	}
	out.WriteString("    </testcase>\n")
}

func writeJUnitFailure(out *strings.Builder, evaluation model.Evaluation, options Options) {
	lines := make([]string, 0, len(evaluation.Differences))
	for _, difference := range evaluation.Differences {
		if difference.Accepted {
			continue
		}
		oldValue, newValue := displayValue(difference.Field, difference.Old, difference.New, options)
		oldValue, newValue = junitTruncateValue(oldValue, junitValueLimit), junitTruncateValue(newValue, junitValueLimit)
		lines = append(lines, fmt.Sprintf("%s %s: old=%s new=%s",
			difference.Code, difference.Field, oldValue, newValue))
	}
	message := "DIFFERENT"
	if len(lines) != 0 {
		message = fmt.Sprintf("%d differences", len(lines))
		if len(lines) == 1 {
			message = "1 difference"
		}
	}
	fmt.Fprintf(out, "      <failure message=\"%s\" type=\"DIFFERENT\">%s</failure>\n",
		junitMessageAttr(message), junitTextLines(lines))
}

// hasJUnitSystemOut reports whether the case has accepted differences to show.
func hasJUnitSystemOut(evaluation model.Evaluation) bool {
	for _, difference := range evaluation.Differences {
		if difference.Accepted {
			return true
		}
	}
	return false
}

// junitSystemOut lists the accepted differences with their exception id and
// reason, so acceptance stays visible without failing the case (ADR 0007).
func junitSystemOut(evaluation model.Evaluation, options Options) []string {
	lines := make([]string, 0, len(evaluation.Differences))
	for _, difference := range evaluation.Differences {
		if !difference.Accepted {
			continue
		}
		oldValue, newValue := displayValue(difference.Field, difference.Old, difference.New, options)
		oldValue, newValue = junitTruncateValue(oldValue, junitValueLimit), junitTruncateValue(newValue, junitValueLimit)
		lines = append(lines, fmt.Sprintf("accepted: exception=%s field=%s old=%s new=%s reason=%s",
			difference.ExceptionID, difference.Field, oldValue, newValue, difference.Reason))
	}
	return lines
}

func junitSkipped(evaluation model.Evaluation) bool {
	return evaluation.Outcome == model.OutcomeInconclusive && junitSkippedReasons[evaluation.Error]
}

// junitReason redacts a probe error like the table and JSON reports do.
func junitReason(evaluation model.Evaluation, options Options) string {
	if options.ShowSensitive {
		return evaluation.Error
	}
	return redact.Text(evaluation.Error)
}

// junitSafe turns a value into visible text first (ADR 0006) and also escapes
// U+FFFE and U+FFFF, the two BMP runes XML 1.0 forbids.
func junitSafe(value string) string {
	value = safeCell(value)
	return strings.NewReplacer("\ufffe", `\ufffe`, "\uffff", `\uffff`).Replace(value)
}

// junitText escapes a value for XML element text.
func junitText(value string) string {
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(junitSafe(value)))
	return escaped.String()
}

// junitTextLines escapes each line of a rendered list and joins them with the
// renderer's own newlines.
func junitTextLines(lines []string) string {
	escaped := make([]string, len(lines))
	for index, line := range lines {
		escaped[index] = junitText(line)
	}
	return strings.Join(escaped, "\n")
}

// junitAttr escapes a value for an XML attribute. Control characters and
// newlines are already visible escapes, so no raw newline reaches an attribute.
func junitAttr(value string) string {
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(junitSafe(value)))
	return escaped.String()
}

// junitMessageAttr escapes a failure, error or skipped message attribute and
// caps it at junitMessageLimit runes; the full text stays in the element body.
func junitMessageAttr(value string) string {
	value = junitSafe(value)
	if runes := []rune(value); len(runes) > junitMessageLimit {
		value = string(runes[:junitMessageLimit-3]) + "..."
	}
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(value))
	return escaped.String()
}

// junitCapText caps a raw value at limit runes before it is control-escaped,
// so a multi-byte rune is never cut.
func junitCapText(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return junitRunePrefix(value, limit-3) + "..."
}

// junitCapWithSuffix caps base so that base plus suffix fits in limit runes.
func junitCapWithSuffix(base, suffix string, limit int) string {
	available := limit - utf8.RuneCountInString(suffix)
	if utf8.RuneCountInString(base) <= available {
		return base + suffix
	}
	if available <= 3 {
		return junitRunePrefix(suffix, limit)
	}
	return junitRunePrefix(base, available-3) + "..." + suffix
}

// junitTruncateValue caps a difference value at limit runes and reports how
// many runes were cut.
func junitTruncateValue(value string, limit int) string {
	total := utf8.RuneCountInString(value)
	if total <= limit {
		return value
	}
	keep := limit
	var suffix string
	for {
		suffix = fmt.Sprintf("... (truncated %d runes)", total-keep)
		if keep+utf8.RuneCountInString(suffix) <= limit {
			break
		}
		keep -= keep + utf8.RuneCountInString(suffix) - limit
	}
	return junitRunePrefix(value, keep) + suffix
}

// junitRunePrefix returns the first limit runes of value, counting each
// invalid UTF-8 byte as one rune and leaving the bytes untouched.
func junitRunePrefix(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	count := 0
	for index := range value {
		if count == limit {
			return value[:index]
		}
		count++
	}
	return value
}
