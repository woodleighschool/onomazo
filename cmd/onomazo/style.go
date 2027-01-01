package main

import (
	"io"
	"os"

	"github.com/fatih/color"
	"golang.org/x/term"
)

// textStyle colours terminal output; other writers receive plain text.
type textStyle struct {
	enabled bool
}

func terminalOutput(out io.Writer) bool {
	if writer, ok := out.(reportWriter); ok {
		out = writer.Writer
	}
	file, ok := out.(*os.File)
	return ok && term.IsTerminal(int(file.Fd())) && os.Getenv("TERM") != "dumb"
}

func newTextStyle(out io.Writer) textStyle {
	return textStyle{enabled: terminalOutput(out) && os.Getenv("NO_COLOR") == "" && os.Getenv("CI") == ""}
}

func (s textStyle) paint(text string, attributes ...color.Attribute) string {
	if !s.enabled || text == "" {
		return text
	}
	style := color.New(attributes...)
	style.EnableColor()
	return style.Sprint(text)
}

func (s textStyle) label(name string) string {
	return s.paint(name+":", color.FgCyan)
}

func (s textStyle) title(subject string) string {
	return s.paint(subject+":", color.Bold)
}

func (s textStyle) result(mark string, attribute color.Attribute, subject string) string {
	return s.paint(mark, attribute) + " " + s.title(subject)
}
