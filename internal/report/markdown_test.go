package report

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/model"
	"github.com/HarnageaGabriel/varco/internal/plan"
)

func equivalentMarkdownReport() model.RunReport {
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeEquivalent,
		Coverage:      model.Coverage{Planned: 1, Executed: 1, Equivalent: 1},
		Repeat:        1,
		BodyPolicy:    "2xx",
		Cases: []model.Evaluation{{
			CaseID:  "aaaaaaaaaaaa",
			Host:    "app.example.com",
			Method:  "GET",
			Path:    "/",
			Family:  "base",
			Outcome: model.OutcomeEquivalent,
		}},
		Run: &model.RunInfo{Tool: model.RunTool{Version: "dev", Commit: "unknown"}},
	}
}

func hostileMarkdownReport() model.RunReport {
	long := strings.Repeat("long-value-", 40)
	hostile := "evil|`<script>` [x](http://evil) ![i](http://evil) @user #1\nline2\rline3"
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeDifferent,
		Coverage:      model.Coverage{Planned: 1, Executed: 1, Different: 1},
		Repeat:        1,
		BodyPolicy:    "2xx",
		Cases: []model.Evaluation{{
			CaseID:  "hostile-case",
			Host:    "evil.example.com|`<script>",
			Method:  "GET",
			Path:    "/" + hostile + "/" + long,
			Family:  "base",
			Outcome: model.OutcomeDifferent,
			Differences: []model.Difference{
				{Code: diag.CodeCompareHeader, Field: "header.x-evil", Old: hostile, New: long},
				{Code: diag.CodeCompareStatus, Field: "status", Old: "200", New: "404"},
			},
		}},
		Warnings: []plan.Warning{{
			Code:    diag.CodePlanWildcardHost,
			Ingress: "evil|`",
			Message: hostile,
		}},
		Unsupported: []plan.Finding{{
			Code:       diag.CodePlanAnnotationNotTestable,
			Ingress:    "api",
			Annotation: "ann|`",
			Message:    hostile,
		}},
	}
}

func TestMarkdownCode(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"empty", "", "-"},
		{"plain", "plain text", "`plain text`"},
		{"non ascii", "grüße 日本語", "`grüße 日本語`"},
		{"pipe", "a|b", "`a\\|b`"},
		{"one backtick", "a`b", "``a`b``"},
		{"three backticks", "a```b", "````a```b````"},
		{"leading and trailing backtick", "`a`", "`` `a` ``"},
		{"mention", "@octocat", "`@octocat`"},
		{"issue ref", "#123", "`#123`"},
		{"cross repo ref", "GH-123", "`GH-123`"},
		{"email", "user@example.com", "`user@example.com`"},
		{"math", "$x^2$", "`$x^2$`"},
		{"emoji", ":shipit:", "`:shipit:`"},
		{"link", "[x](http://evil)", "`[x](http://evil)`"},
		{"image", "![i](http://evil)", "`![i](http://evil)`"},
		{"html", "<script>", "`<script>`"},
		{"entity", "&amp;", "`&amp;`"},
		{"trailing backslash", `a\`, "`a\\`"},
		{"bidi override", "a\u202eb", "`a\\u202Eb`"},
		{"zero width space", "a\u200bb", "`a\\u200Bb`"},
		{"left-to-right mark", "a\u200eb", "`a\\u200Eb`"},
		{"right-to-left mark", "a\u200fb", "`a\\u200Fb`"},
		{"arabic letter mark", "a\u061cb", "`a\\u061Cb`"},
		{"tab", "a\tb", "`a\\x09b`"},
		{"invalid utf8", "a\xffb", "`a\\xffb`"},
		{"newline", "a\nb", "`a b`"},
		{"crlf", "a\r\nb", "`a b`"},
		{"cr", "a\rb", "`a b`"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := markdownCode(test.value); got != test.want {
				t.Fatalf("markdownCode(%q) = %q, want %q", test.value, got, test.want)
			}
		})
	}
}

func TestRunMarkdownGoldens(t *testing.T) {
	tests := []struct {
		name   string
		file   string
		report func() model.RunReport
	}{
		{"equivalent", "markdown_equivalent.golden", equivalentMarkdownReport},
		{"accepted", "markdown_accepted.golden", runFixture},
		{"capped", "markdown_capped.golden", func() model.RunReport { return benchRunReport(60) }},
		{"hostile", "markdown_hostile.golden", hostileMarkdownReport},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var buffer bytes.Buffer
			if err := RunMarkdown(&buffer, test.report(), Options{}); err != nil {
				t.Fatal(err)
			}
			goldenRun(t, test.file, buffer.Bytes())
		})
	}
}

func TestRunMarkdownRedaction(t *testing.T) {
	var redacted, sensitive bytes.Buffer
	if err := RunMarkdown(&redacted, runFixture(), Options{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(redacted.String(), "old-secret") || !strings.Contains(redacted.String(), "REDACTED") {
		t.Fatalf("redacted markdown = %s", redacted.String())
	}
	if err := RunMarkdown(&sensitive, runFixture(), Options{ShowSensitive: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sensitive.String(), "old-secret") {
		t.Fatalf("show-sensitive markdown = %s", sensitive.String())
	}
}

func TestRunMarkdownCapCountsRows(t *testing.T) {
	cases := make([]model.Evaluation, 0, 50)
	for index := 0; index < 49; index++ {
		cases = append(cases, model.Evaluation{
			CaseID:  fmt.Sprintf("case-%02d", index),
			Host:    "app.example.com",
			Method:  "GET",
			Path:    fmt.Sprintf("/case-%02d", index),
			Family:  "base",
			Outcome: model.OutcomeDifferent,
			Differences: []model.Difference{{
				Code: diag.CodeCompareStatus, Field: "status", Old: "200", New: "404",
			}},
		})
	}
	cases = append(cases, model.Evaluation{
		CaseID:  "last-case",
		Host:    "app.example.com",
		Method:  "GET",
		Path:    "/last",
		Family:  "base",
		Outcome: model.OutcomeDifferent,
		Differences: []model.Difference{
			{Code: diag.CodeCompareStatus, Field: "status", Old: "old-a", New: "new-a"},
			{Code: diag.CodeCompareStatus, Field: "status", Old: "old-b", New: "new-b"},
			{Code: diag.CodeCompareStatus, Field: "status", Old: "old-c", New: "new-c"},
		},
	})
	report := model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeDifferent,
		Coverage:      model.Coverage{Planned: 50, Executed: 50, Different: 50},
		Cases:         cases,
	}
	var buffer bytes.Buffer
	if err := RunMarkdown(&buffer, report, Options{}); err != nil {
		t.Fatal(err)
	}
	output := buffer.String()
	if !strings.Contains(output, "\nand 2 more cases; see the JSON report.\n") {
		t.Fatalf("markdown cap line missing:\n%s", output)
	}
	if !strings.Contains(output, "old-a") || strings.Contains(output, "old-b") || strings.Contains(output, "old-c") {
		t.Fatalf("markdown cap did not count rows, not cases:\n%s", output)
	}
}

func TestRunMarkdownHostileInert(t *testing.T) {
	var buffer bytes.Buffer
	if err := RunMarkdown(&buffer, hostileMarkdownReport(), Options{}); err != nil {
		t.Fatal(err)
	}
	output := buffer.String()
	assertNoControlBytes(t, "markdown", output)
	for _, wrapped := range []string{
		"``evil\\|`<script>` [x](http://evil) ![i](http://evil) @user #1 line2 line3``",
		"``evil.example.com\\|`<script>``",
		"``VAR-PLAN-0001 api ann\\|`: evil\\|`<script>` [x](http://evil) ![i](http://evil) @user #1 line2 line3``",
		"``VAR-PLAN-0004 evil\\|`: evil\\|`<script>` [x](http://evil) ![i](http://evil) @user #1 line2 line3``",
		"`200`",
	} {
		if !strings.Contains(output, wrapped) {
			t.Fatalf("hostile markdown missing code span %q:\n%s", wrapped, output)
		}
	}
}
