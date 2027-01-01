package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/fatih/color"

	"github.com/woodleighschool/onomazo/internal/app"
	"github.com/woodleighschool/onomazo/internal/planner"
)

type reconciliationReport struct {
	Devices []app.Result  `json:"devices"`
	Summary reportSummary `json:"summary"`
	Error   string        `json:"error,omitempty"`
}

type reportSummary struct {
	Total    int                    `json:"total"`
	Statuses map[planner.Status]int `json:"statuses"`
	Actions  map[app.Action]int     `json:"actions"`
}

type reportError struct {
	command string
	cause   error
}

func (e *reportError) Error() string {
	return e.command + ": " + strings.SplitN(e.cause.Error(), "\n", 2)[0]
}
func (e *reportError) Unwrap() error { return e.cause }

type reportOptions struct {
	apply, verbose, json bool
}

func writeReport(writer io.Writer, options reportOptions, results []app.Result, runErr error) error {
	if results == nil {
		return nil
	}
	report := reconciliationReport{
		Devices: results,
		Summary: reportSummary{Total: len(results), Statuses: make(map[planner.Status]int), Actions: make(map[app.Action]int)},
	}
	var retrying int
	for _, result := range results {
		report.Summary.Statuses[result.Status]++
		if result.Action != "" {
			report.Summary.Actions[result.Action]++
		}
		if result.Action == app.ActionPending && !result.RetryAt.IsZero() {
			retrying++
		}
	}
	if runErr != nil {
		report.Error = runErr.Error()
	}
	if options.json {
		encoder := json.NewEncoder(writer)
		encoder.SetEscapeHTML(false)
		return encoder.Encode(report)
	}

	style := newTextStyle(writer)
	var text strings.Builder
	for _, result := range results {
		switch result.Status {
		case planner.StatusExcluded, planner.StatusUnchanged, planner.StatusUnmanaged:
			if !options.verbose && result.Error == "" {
				continue
			}
		case planner.StatusRename, planner.StatusInvalid, planner.StatusUnresolved:
		}
		writeDevice(&text, style, result, options)
	}
	if text.Len() > 0 {
		text.WriteByte('\n')
	}
	title := "Plan"
	if options.apply {
		title = "Apply"
	}
	if runErr != nil {
		title += " incomplete"
	}
	noun := "devices"
	if len(results) == 1 {
		noun = "device"
	}
	fmt.Fprintf(&text, "%s %d %s", style.title(title), len(results), noun)
	count := func(n int, label string) {
		if n > 0 {
			fmt.Fprintf(&text, ", %d %s", n, label)
		}
	}
	statuses, actions := report.Summary.Statuses, report.Summary.Actions
	if options.apply {
		count(actions[app.ActionSubmitted], "submitted")
		count(actions[app.ActionPending]-retrying, "pending confirmation")
		count(retrying, "awaiting retry")
		count(actions[app.ActionFailed], "failed")
		count(actions[app.ActionPlanned], "not submitted")
	} else {
		count(statuses[planner.StatusRename], "planned")
	}
	for _, status := range []planner.Status{planner.StatusUnchanged, planner.StatusExcluded, planner.StatusUnmanaged, planner.StatusInvalid, planner.StatusUnresolved} {
		count(statuses[status], string(status))
	}
	text.WriteByte('\n')
	_, err := io.WriteString(writer, text.String())
	return err
}

func writeDevice(text *strings.Builder, style textStyle, result app.Result, options reportOptions) {
	outcome := string(result.Status)
	mark, attribute := "✓", color.FgHiGreen
	switch result.Status {
	case planner.StatusRename:
		mark, attribute = "→", color.FgHiCyan
		switch result.Action {
		case app.ActionPlanned, "":
			outcome = "planned"
			if options.apply {
				outcome, mark, attribute = "not submitted", "–", color.Faint
			}
		case app.ActionSubmitted:
			outcome = "submitted"
		case app.ActionPending:
			mark, attribute = "–", color.Faint
			outcome = "pending confirmation"
			if !result.RetryAt.IsZero() {
				mark, attribute = "!", color.FgHiYellow
				outcome = "awaiting retry from " + result.RetryAt.UTC().Format(time.RFC3339)
			}
		case app.ActionFailed:
			outcome, mark, attribute = "failed", "✗", color.FgHiRed
		}
	case planner.StatusInvalid, planner.StatusUnresolved:
		mark, attribute = "!", color.FgHiYellow
	case planner.StatusExcluded, planner.StatusUnchanged, planner.StatusUnmanaged:
	}
	if result.Error != "" && result.Action != app.ActionPending {
		mark, attribute = "✗", color.FgHiRed
	}
	device := humanText(result.Source + "/" + result.Namespace + "/" + result.ID)
	if result.SerialNumber != "" {
		if options.verbose || result.Error != "" || result.Status == planner.StatusInvalid || result.Status == planner.StatusUnresolved {
			device += " (" + humanText(result.SerialNumber) + ")"
		} else {
			device = humanText(result.Source + "/" + result.Namespace + "/" + result.SerialNumber)
		}
	}
	name := strconv.Quote(result.CurrentName)
	if result.Status == planner.StatusRename && result.DesiredName != result.CurrentName {
		name = style.paint(name, color.Faint) + " → " + style.paint(strconv.Quote(result.DesiredName), color.FgHiGreen)
	}
	fmt.Fprintf(text, "%s %s (%s)\n", style.result(mark, attribute, device), name, outcome)
	if options.verbose && result.Rule != "" {
		fmt.Fprintln(text, "  "+style.label("Rule"), humanText(result.Rule))
	}
	if options.verbose && result.User != "" {
		fmt.Fprintln(text, "  "+style.label("User"), humanText(result.User))
	}
	if result.Status == planner.StatusInvalid && result.DesiredName != "" {
		fmt.Fprintln(text, "  "+style.label("Desired name"), strconv.Quote(result.DesiredName))
	}
	if result.Reason != "" && (options.verbose || result.Status == planner.StatusInvalid || result.Status == planner.StatusUnresolved) {
		fmt.Fprintf(text, "  %s\n", humanText(result.Reason))
	}
	if options.verbose && result.Attempts > 0 {
		fmt.Fprintln(text, "  "+style.label("Attempts"), result.Attempts)
	}
	if result.Error != "" {
		fmt.Fprintf(text, "  %s\n", style.paint(humanText(result.Error), color.FgHiRed))
	}
}

// humanText escapes the characters in one value that could reshape a report
// or control a terminal. Printable text, including non-ASCII letters, is unchanged.
func humanText(value string) string {
	var text strings.Builder
	for _, r := range value {
		if strconv.IsPrint(r) {
			text.WriteRune(r)
		} else {
			quoted := strconv.QuoteRune(r)
			text.WriteString(quoted[1 : len(quoted)-1])
		}
	}
	return text.String()
}
