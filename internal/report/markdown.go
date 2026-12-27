package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/HarnageaGabriel/varco/internal/model"
)

// markdownRowLimit caps the non-equivalent case table so a step summary stays
// readable. The cap counts table rows, not cases: a DIFFERENT case with
// several differences contributes one row per difference.
const markdownRowLimit = 50

// RunMarkdown writes the run report as a GitHub-flavoured Markdown summary: a
// verdict heading, a coverage table, a capped table of non-equivalent cases,
// and the plan findings as bullets. Every remote value comes from a probed
// server or a manifest, so it is redacted and control-escaped like the table
// output, then rendered as an inline code span so GitHub cannot autolink,
// mention, render math or emoji, or inject HTML from it
// (docs/adr/0006-redaction.md).
func RunMarkdown(w io.Writer, report model.RunReport, options Options) error {
	var out strings.Builder
	fmt.Fprintf(&out, "## varco: %s\n\n", string(report.Verdict))
	out.WriteString("| planned | executed | equivalent | different | inconclusive | skipped |\n")
	out.WriteString("|---|---|---|---|---|---|\n")
	fmt.Fprintf(&out, "| %d | %d | %d | %d | %d | %d |\n",
		report.Coverage.Planned, report.Coverage.Executed, report.Coverage.Equivalent,
		report.Coverage.Different, report.Coverage.Inconclusive, report.Coverage.Skipped)
	rows := markdownCaseRows(report, options)
	if len(rows) != 0 {
		out.WriteString("\n| host | method | path | family | field | old | new | exception |\n")
		out.WriteString("|---|---|---|---|---|---|---|---|\n")
		shown := rows
		more := 0
		if len(shown) > markdownRowLimit {
			more = len(shown) - markdownRowLimit
			shown = shown[:markdownRowLimit]
		}
		for _, row := range shown {
			out.WriteString("| " + strings.Join(row, " | ") + " |\n")
		}
		if more != 0 {
			fmt.Fprintf(&out, "\nand %d more cases; see the JSON report.\n", more)
		}
	}
	findings := markdownFindings(report)
	if len(findings) != 0 {
		out.WriteString("\n")
		for _, finding := range findings {
			out.WriteString("- " + finding + "\n")
		}
	}
	if report.Run != nil {
		fmt.Fprintf(&out, "\nvarco %s\n", report.Run.Tool.Version)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// markdownCaseRows returns the rows of the non-equivalent case table, with
// every remote cell already redacted and wrapped as code. body values are
// shortened exactly like the table format.
func markdownCaseRows(report model.RunReport, options Options) [][]string {
	var rows [][]string
	for _, evaluation := range reportableCases(report) {
		if len(evaluation.Differences) == 0 {
			rows = append(rows, markdownRow(evaluation, "-", "-", "-", "-"))
			continue
		}
		for _, difference := range evaluation.Differences {
			oldValue, newValue := displayValue(difference.Field, difference.Old, difference.New, options)
			oldValue, newValue = shortenBody(difference.Field, oldValue), shortenBody(difference.Field, newValue)
			exception := "-"
			if difference.Accepted {
				exception = difference.ExceptionID
			}
			rows = append(rows, markdownRow(evaluation, difference.Field, oldValue, newValue, exception))
		}
	}
	return rows
}

func markdownRow(evaluation model.Evaluation, field, oldValue, newValue, exception string) []string {
	return []string{
		markdownCode(evaluation.Host),
		markdownCode(evaluation.Method),
		markdownCode(evaluation.Path),
		markdownCode(evaluation.Family),
		markdownCode(field),
		markdownCode(oldValue),
		markdownCode(newValue),
		markdownCode(exception),
	}
}

// markdownFindings renders the unsupported findings and warnings the table
// format reports, one code-spanned bullet per entry.
func markdownFindings(report model.RunReport) []string {
	lines := make([]string, 0, len(report.Unsupported)+len(report.Warnings))
	for _, finding := range report.Unsupported {
		lines = append(lines, markdownCode(fmt.Sprintf("%s %s %s: %s", finding.Code, finding.Ingress, findingTarget(finding), finding.Message)))
	}
	for _, warning := range sortedWarnings(report.Warnings) {
		lines = append(lines, markdownCode(fmt.Sprintf("%s %s: %s", warning.Code, warning.Ingress, warning.Message)))
	}
	return lines
}

// markdownCode renders one remote value as an inline code span. Newlines and
// carriage returns become spaces first so a value cannot end a table row;
// safeCell then escapes control bytes and invalid UTF-8 (ADR 0006) and bidi
// and zero-width characters become visible \uXXXX escapes. The fence is one
// backtick longer than the longest run in the value, a value that starts or
// ends with a backtick gets padding spaces inside the fence, and pipes are
// escaped for GFM table cells. An empty value renders as a dash.
func markdownCode(value string) string {
	value = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(value)
	value = safeCell(value)
	if value == "" {
		return "-"
	}
	var escaped strings.Builder
	for _, char := range value {
		switch char {
		case '\u202a', '\u202b', '\u202c', '\u202d', '\u202e',
			'\u2066', '\u2067', '\u2068', '\u2069', '\u061c', '\u200e', '\u200f',
			'\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
			fmt.Fprintf(&escaped, `\u%04X`, char)
		default:
			escaped.WriteRune(char)
		}
	}
	body := strings.ReplaceAll(escaped.String(), "|", `\|`)
	fence := strings.Repeat("`", 1+longestBacktickRun(body))
	if strings.HasPrefix(body, "`") || strings.HasSuffix(body, "`") {
		body = " " + body + " "
	}
	return fence + body + fence
}

func longestBacktickRun(value string) int {
	longest, run := 0, 0
	for index := 0; index < len(value); index++ {
		if value[index] == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	return longest
}
