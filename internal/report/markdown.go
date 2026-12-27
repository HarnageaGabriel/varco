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
// and the plan findings as bullets. Every value comes from a probed server or
// a manifest, so it is redacted and control-escaped like the table output,
// then Markdown-escaped for a table cell (docs/adr/0006-redaction.md).
func RunMarkdown(w io.Writer, report model.RunReport, options Options) error {
	var out strings.Builder
	fmt.Fprintf(&out, "## varco: %s\n\n", markdownCell(string(report.Verdict)))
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
		fmt.Fprintf(&out, "\nvarco %s\n", markdownCell(report.Run.Tool.Version))
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// markdownCaseRows returns the rows of the non-equivalent case table, with
// every cell already redacted and escaped. body values are shortened exactly
// like the table format.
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
		markdownCell(evaluation.Host),
		markdownCell(evaluation.Method),
		markdownCell(evaluation.Path),
		markdownCell(evaluation.Family),
		markdownCell(field),
		markdownCell(oldValue),
		markdownCell(newValue),
		markdownCell(exception),
	}
}

// markdownFindings renders the unsupported findings and warnings the table
// format reports, one escaped bullet per entry.
func markdownFindings(report model.RunReport) []string {
	lines := make([]string, 0, len(report.Unsupported)+len(report.Warnings))
	for _, finding := range report.Unsupported {
		lines = append(lines, markdownCell(fmt.Sprintf("%s %s %s: %s", finding.Code, finding.Ingress, findingTarget(finding), finding.Message)))
	}
	for _, warning := range sortedWarnings(report.Warnings) {
		lines = append(lines, markdownCell(fmt.Sprintf("%s %s: %s", warning.Code, warning.Ingress, warning.Message)))
	}
	return lines
}

// markdownCell escapes one remote value for a Markdown table cell. Newlines
// and carriage returns become spaces first so a value cannot end the row;
// safeCell then escapes control bytes and invalid UTF-8 (ADR 0006). Markdown
// table, code, HTML, link, image, emphasis, autolink, mention and
// issue-reference syntax is backslash-escaped. An empty value renders as a dash.
func markdownCell(value string) string {
	value = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(value)
	value = safeCell(value)
	if value == "" {
		return "-"
	}
	var out strings.Builder
	out.Grow(len(value))
	for index := 0; index < len(value); index++ {
		char := value[index]
		switch char {
		case '\\', '`', '|', '<', '>', '&', '[', ']', '!', '*', '_', '~', '@', '#':
			out.WriteByte('\\')
		case ':':
			if strings.HasPrefix(value[index+1:], "//") {
				out.WriteByte('\\')
			}
		case '.':
			if index >= 3 && strings.EqualFold(value[index-3:index], "www") {
				out.WriteByte('\\')
			}
		}
		out.WriteByte(char)
	}
	return out.String()
}
