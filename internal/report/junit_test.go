package report

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/model"
)

func inconclusiveJUnitReport() model.RunReport {
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeInconclusive,
		Coverage:      model.Coverage{Planned: 1, Executed: 1, Inconclusive: 1},
		Cases: []model.Evaluation{{
			CaseID:  "cccccccccccc",
			Host:    "api.example.com",
			Method:  "GET",
			Path:    "/health",
			Family:  "base",
			Outcome: model.OutcomeInconclusive,
			Error:   "VAR-NET-0001: probe refused",
		}},
	}
}

func skippedJUnitReport() model.RunReport {
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeInconclusive,
		Coverage:      model.Coverage{Planned: 2, Executed: 0, Inconclusive: 2, Skipped: 2},
		Cases: []model.Evaluation{
			{CaseID: "case-1", Host: "api.example.com", Method: "GET", Path: "/a", Family: "base", Outcome: model.OutcomeInconclusive, Error: "cancelled"},
			{CaseID: "case-2", Host: "api.example.com", Method: "GET", Path: "/b", Family: "base", Outcome: model.OutcomeInconclusive, Error: "budget"},
		},
	}
}

func multihostJUnitReport() model.RunReport {
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeEquivalent,
		Coverage:      model.Coverage{Planned: 4, Executed: 4, Equivalent: 4},
		Cases: []model.Evaluation{
			{CaseID: "z-1", Host: "z.example.com", Method: "GET", Path: "/one", Family: "base", Outcome: model.OutcomeEquivalent},
			{CaseID: "a-1", Host: "a.example.com", Method: "GET", Path: "/one", Family: "base", Outcome: model.OutcomeEquivalent},
			{CaseID: "z-2", Host: "z.example.com", Method: "GET", Path: "/two", Family: "base", Outcome: model.OutcomeEquivalent},
			{CaseID: "m-1", Host: "m.example.com", Method: "GET", Path: "/one", Family: "base", Outcome: model.OutcomeEquivalent},
		},
	}
}

func hostileJUnitReport() model.RunReport {
	long := strings.Repeat("long-value-", 40)
	hostile := "evil<&>\"']]>]]\x00\x1b[31m\nline2\r\u202e\U0001f389\ufffe\xff"
	host := "evil.example.com" + hostile
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeDifferent,
		Coverage:      model.Coverage{Planned: 2, Executed: 2, Different: 1, Inconclusive: 1},
		Cases: []model.Evaluation{
			{
				CaseID:  "hostile",
				Host:    host,
				Method:  "GET",
				Path:    "/" + hostile + "/" + long,
				Family:  "base",
				Outcome: model.OutcomeDifferent,
				Differences: []model.Difference{
					{Code: diag.CodeCompareHeader, Field: "header.x-evil", Old: hostile, New: long},
					{Code: diag.CodeCompareStatus, Field: "status", Old: "200", New: "404"},
				},
			},
			{
				CaseID:  "hostile-error",
				Host:    host,
				Method:  "GET",
				Path:    "/err",
				Family:  "base",
				Outcome: model.OutcomeInconclusive,
				Error:   "VAR-NET-0001: " + hostile + long,
			},
		},
	}
}

func collisionJUnitReport() model.RunReport {
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeDifferent,
		Coverage:      model.Coverage{Planned: 4, Executed: 4, Equivalent: 2, Different: 2},
		Cases: []model.Evaluation{
			{CaseID: "111111111111", Host: "shop.example.com", Method: "GET", Path: "/cart", Family: "host-variant", Outcome: model.OutcomeEquivalent},
			{
				CaseID:  "222222222222",
				Host:    "shop.example.com",
				Method:  "GET",
				Path:    "/cart",
				Family:  "host-variant",
				Outcome: model.OutcomeDifferent,
				Differences: []model.Difference{
					{Code: diag.CodeCompareStatus, Field: "status", Old: "200", New: "404"},
				},
			},
			{CaseID: "333333333333", Host: "shop.example.com", Method: "GET", Path: "/cart", Family: "host-variant", Outcome: model.OutcomeEquivalent},
			{
				CaseID:  "444444444444",
				Host:    "shop.example.com",
				Method:  "GET",
				Path:    "/orders",
				Family:  "rewrite",
				Outcome: model.OutcomeDifferent,
				Differences: []model.Difference{
					{Code: diag.CodeCompareStatus, Field: "status", Old: "200", New: "301"},
				},
			},
		},
	}
}

func TestRunJUnitGoldens(t *testing.T) {
	tests := []struct {
		name   string
		file   string
		report func() model.RunReport
	}{
		{"equivalent", "junit_equivalent.golden", equivalentMarkdownReport},
		{"different", "junit_different.golden", runFixture},
		{"inconclusive", "junit_inconclusive.golden", inconclusiveJUnitReport},
		{"skipped", "junit_skipped.golden", skippedJUnitReport},
		{"multihost", "junit_multihost.golden", multihostJUnitReport},
		{"hostile", "junit_hostile.golden", hostileJUnitReport},
		{"collision", "junit_collision.golden", collisionJUnitReport},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var buffer bytes.Buffer
			if err := RunJUnit(&buffer, test.report(), Options{}); err != nil {
				t.Fatal(err)
			}
			goldenRun(t, test.file, buffer.Bytes())
		})
	}
}

type junitGoldenElement struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

type junitGoldenCase struct {
	Classname string              `xml:"classname,attr"`
	Name      string              `xml:"name,attr"`
	Time      string              `xml:"time,attr"`
	Failure   *junitGoldenElement `xml:"failure"`
	Error     *junitGoldenElement `xml:"error"`
	Skipped   *junitGoldenElement `xml:"skipped"`
	SystemOut *string             `xml:"system-out"`
}

type junitGoldenSuite struct {
	Name     string            `xml:"name,attr"`
	Tests    int               `xml:"tests,attr"`
	Failures int               `xml:"failures,attr"`
	Errors   int               `xml:"errors,attr"`
	Skipped  int               `xml:"skipped,attr"`
	Time     string            `xml:"time,attr"`
	Cases    []junitGoldenCase `xml:"testcase"`
}

type junitGoldenDocument struct {
	XMLName  xml.Name           `xml:"testsuites"`
	Name     string             `xml:"name,attr"`
	Tests    int                `xml:"tests,attr"`
	Failures int                `xml:"failures,attr"`
	Errors   int                `xml:"errors,attr"`
	Skipped  int                `xml:"skipped,attr"`
	Time     string             `xml:"time,attr"`
	Suites   []junitGoldenSuite `xml:"testsuite"`
}

// Source: Jenkins/Ant JUnit XML flavour; every golden must be well-formed XML
// and its tests/failures/errors/skipped attributes must count the testcase
// children.
func TestRunJUnitGoldensWellFormed(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "run", "junit_*.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 6 {
		t.Fatalf("junit goldens = %d, want at least 6", len(files))
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			decoder := xml.NewDecoder(bytes.NewReader(data))
			var document junitGoldenDocument
			if err := decoder.Decode(&document); err != nil {
				t.Fatalf("golden is not well-formed XML: %v\n%s", err, data)
			}
			for {
				_, err := decoder.Token()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatalf("golden has trailing invalid XML: %v", err)
				}
			}
			if document.Name != "varco" || document.Time != "0" {
				t.Fatalf("root attributes = %q/%q, want varco/0", document.Name, document.Time)
			}
			var tests, failures, errors, skipped int
			for _, suite := range document.Suites {
				var suiteTests, suiteFailures, suiteErrors, suiteSkipped int
				for _, testcase := range suite.Cases {
					suiteTests++
					if testcase.Failure != nil {
						suiteFailures++
						assertJUnitMessageBound(t, testcase.Failure)
					}
					if testcase.Error != nil {
						suiteErrors++
						assertJUnitMessageBound(t, testcase.Error)
					}
					if testcase.Skipped != nil {
						suiteSkipped++
						assertJUnitMessageBound(t, testcase.Skipped)
					}
				}
				if suite.Tests != suiteTests || suite.Failures != suiteFailures ||
					suite.Errors != suiteErrors || suite.Skipped != suiteSkipped {
					t.Fatalf("suite %q counts = %d/%d/%d/%d, want %d/%d/%d/%d",
						suite.Name, suite.Tests, suite.Failures, suite.Errors, suite.Skipped,
						suiteTests, suiteFailures, suiteErrors, suiteSkipped)
				}
				tests += suiteTests
				failures += suiteFailures
				errors += suiteErrors
				skipped += suiteSkipped
			}
			if document.Tests != tests || document.Failures != failures ||
				document.Errors != errors || document.Skipped != skipped {
				t.Fatalf("root counts = %d/%d/%d/%d, want %d/%d/%d/%d",
					document.Tests, document.Failures, document.Errors, document.Skipped,
					tests, failures, errors, skipped)
			}
		})
	}
}

func assertJUnitMessageBound(t *testing.T, element *junitGoldenElement) {
	t.Helper()
	if runes := utf8.RuneCountInString(element.Message); runes > junitMessageLimit {
		t.Fatalf("message attribute is %d runes, want at most %d", runes, junitMessageLimit)
	}
}

func TestRunJUnitRedaction(t *testing.T) {
	var redacted, sensitive bytes.Buffer
	if err := RunJUnit(&redacted, runFixture(), Options{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(redacted.String(), "old-secret") || !strings.Contains(redacted.String(), "REDACTED") {
		t.Fatalf("redacted junit = %s", redacted.String())
	}
	if err := RunJUnit(&sensitive, runFixture(), Options{ShowSensitive: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sensitive.String(), "old-secret") {
		t.Fatalf("show-sensitive junit = %s", sensitive.String())
	}
}

func TestRunJUnitZeroCases(t *testing.T) {
	var buffer bytes.Buffer
	if err := RunJUnit(&buffer, model.RunReport{}, Options{}); err != nil {
		t.Fatal(err)
	}
	output := buffer.String()
	if !strings.Contains(output, `tests="0"`) || strings.Contains(output, "<testsuite ") || strings.Contains(output, "<testsuite>") {
		t.Fatalf("zero-case junit = %s", output)
	}
	var document junitGoldenDocument
	if err := xml.Unmarshal(buffer.Bytes(), &document); err != nil {
		t.Fatalf("zero-case junit is not well-formed XML: %v", err)
	}
	if document.Tests != 0 || len(document.Suites) != 0 {
		t.Fatalf("zero-case document = %+v", document)
	}
}

// Source: docs/adr/0006-redaction.md; hostile values stay visible escaped text
// inside well-formed XML.
func TestRunJUnitHostileInert(t *testing.T) {
	var buffer bytes.Buffer
	if err := RunJUnit(&buffer, hostileJUnitReport(), Options{}); err != nil {
		t.Fatal(err)
	}
	output := buffer.String()
	assertNoControlBytes(t, "junit", output)
	for _, want := range []string{`\x00`, `\x1b[31m`, `\xff`, `\ufffe`, `&lt;`, `&amp;`, `&#34;`} {
		if !strings.Contains(output, want) {
			t.Fatalf("hostile junit missing %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, "]]>") {
		t.Fatalf("hostile junit carries a raw CDATA terminator:\n%s", output)
	}
	decoder := xml.NewDecoder(bytes.NewReader(buffer.Bytes()))
	var document junitGoldenDocument
	if err := decoder.Decode(&document); err != nil {
		t.Fatalf("hostile junit is not well-formed XML: %v", err)
	}
	var second bytes.Buffer
	if err := RunJUnit(&second, hostileJUnitReport(), Options{}); err != nil {
		t.Fatal(err)
	}
	if output != second.String() {
		t.Fatal("junit output is not deterministic")
	}
}

func TestRunJUnitTruncatesLongValues(t *testing.T) {
	longHost := strings.Repeat("é", junitNameLimit+50)
	longPath := strings.Repeat("🔥", junitNameLimit+50)
	longOld := strings.Repeat("é", junitValueLimit+100)
	longNew := strings.Repeat("\x1b", junitValueLimit+100)
	report := model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeDifferent,
		Coverage:      model.Coverage{Planned: 1, Executed: 1, Different: 1},
		Cases: []model.Evaluation{{
			CaseID:  "truncate",
			Host:    longHost,
			Method:  "GET",
			Path:    longPath,
			Family:  "base",
			Outcome: model.OutcomeDifferent,
			Differences: []model.Difference{
				{Code: diag.CodeCompareHeader, Field: "header.x", Old: longOld, New: longNew},
				{Code: diag.CodeCompareHeader, Field: "header.y", Old: longOld, New: longNew, Accepted: true, Reason: "ok", ExceptionID: "ex"},
			},
		}},
	}
	var buffer bytes.Buffer
	if err := RunJUnit(&buffer, report, Options{}); err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(buffer.String()) {
		t.Fatal("junit output is not valid UTF-8")
	}
	var document junitGoldenDocument
	if err := xml.Unmarshal(buffer.Bytes(), &document); err != nil {
		t.Fatalf("junit output is not well-formed XML: %v", err)
	}
	if len(document.Suites) != 1 || len(document.Suites[0].Cases) != 1 {
		t.Fatalf("document = %+v", document)
	}
	suite := document.Suites[0]
	testcase := suite.Cases[0]
	for _, value := range []string{suite.Name, testcase.Classname, testcase.Name} {
		if utf8.RuneCountInString(value) > junitNameLimit {
			t.Fatalf("attribute value has %d runes, want at most %d", utf8.RuneCountInString(value), junitNameLimit)
		}
	}
	if testcase.Failure == nil || testcase.SystemOut == nil {
		t.Fatalf("testcase = %+v", testcase)
	}
	for _, text := range []string{testcase.Failure.Text, *testcase.SystemOut} {
		if strings.Count(text, "... (truncated ") != 2 {
			t.Fatalf("text = %q, want two truncation markers", text)
		}
		for index := 0; index < len(text); index++ {
			if text[index] != '\\' {
				continue
			}
			if index+3 >= len(text) || text[index+1] != 'x' || !isHexDigit(text[index+2]) || !isHexDigit(text[index+3]) {
				t.Fatalf("text has a cut escape at %d: %q", index, text[index:])
			}
		}
	}
}

func isHexDigit(char byte) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f' || char >= 'A' && char <= 'F'
}

func TestRunJUnitGroupsSuitesByEscapedHost(t *testing.T) {
	report := model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeEquivalent,
		Coverage:      model.Coverage{Planned: 2, Executed: 2, Equivalent: 2},
		Cases: []model.Evaluation{
			{CaseID: "raw-control", Host: "api.example.com\x1b", Method: "GET", Path: "/a", Family: "base", Outcome: model.OutcomeEquivalent},
			{CaseID: "literal-escape", Host: `api.example.com\x1b`, Method: "GET", Path: "/b", Family: "base", Outcome: model.OutcomeEquivalent},
		},
	}
	var buffer bytes.Buffer
	if err := RunJUnit(&buffer, report, Options{}); err != nil {
		t.Fatal(err)
	}
	var document junitGoldenDocument
	if err := xml.Unmarshal(buffer.Bytes(), &document); err != nil {
		t.Fatalf("junit output is not well-formed XML: %v\n%s", err, buffer.String())
	}
	if len(document.Suites) != 1 {
		t.Fatalf("suites = %d, want 1:\n%s", len(document.Suites), buffer.String())
	}
	suite := document.Suites[0]
	if suite.Name != `api.example.com\x1b` || suite.Tests != 2 || len(suite.Cases) != 2 {
		t.Fatalf("suite = %+v", suite)
	}
	for _, testcase := range suite.Cases {
		if testcase.Classname != suite.Name {
			t.Fatalf("classname = %q, want %q", testcase.Classname, suite.Name)
		}
	}
}

func TestRunJUnitRepeatedCaseIDs(t *testing.T) {
	report := model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeEquivalent,
		Coverage:      model.Coverage{Planned: 2, Executed: 2, Equivalent: 2},
		Cases: []model.Evaluation{
			{CaseID: "same", Host: "api.example.com", Method: "GET", Path: "/a", Family: "base", Outcome: model.OutcomeEquivalent},
			{CaseID: "same", Host: "api.example.com", Method: "GET", Path: "/a", Family: "base", Outcome: model.OutcomeEquivalent},
		},
	}
	var buffer bytes.Buffer
	if err := RunJUnit(&buffer, report, Options{}); err != nil {
		t.Fatal(err)
	}
	var document junitGoldenDocument
	if err := xml.Unmarshal(buffer.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Suites) != 1 || len(document.Suites[0].Cases) != 2 {
		t.Fatalf("document = %+v", document)
	}
	names := []string{document.Suites[0].Cases[0].Name, document.Suites[0].Cases[1].Name}
	want := []string{"GET /a [base] (same)", "GET /a [base] (same)#2"}
	for index := range want {
		if names[index] != want[index] {
			t.Fatalf("names = %v, want %v", names, want)
		}
	}
}
