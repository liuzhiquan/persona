// Package meetingprompts holds the extension-side copies of the meeting answer
// prompt templates. The byte layout mirrors server/internal/prompts/meeting so
// the extension renders the same prompts without importing Core packages.
//
//persona:layer library
package meetingprompts

import (
	"bytes"
	_ "embed"
	"strings"
	"text/template"
)

//go:embed answer.md
var answerSystem string

//go:embed answer_input.md
var answerInput string

func attr(s string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(s)
}

var funcs = template.FuncMap{"attr": attr}

var systemTmpl = template.Must(template.New("answer").Funcs(funcs).Option("missingkey=zero").Parse(answerSystem))
var inputTmpl = template.Must(template.New("answer_input").Funcs(funcs).Option("missingkey=zero").Parse(answerInput))

type calendar struct {
	Title, Location string
	Attendees       []string
}

// Calendar is the phone calendar hint prompt data.
type Calendar = calendar

type line struct{ At, Text string }

// Line is one meeting line prompt entry.
type Line = line

type qa struct{ Question, Answer string }

// QA is an already answered question prompt entry.
type QA = qa

type photo struct {
	N           int
	At, Caption string
	Text, Note  string
}

// Photo is the words of a photo prompt entry.
type Photo = photo

type point struct{ Text, Who string }

// Point is an earlier minutes point.
type Point = point

type action struct{ Who, What, By, DueDate, Todo string }

// Action is an earlier minutes action.
type Action = action

type project struct{ Slug, Name, Status string }

// Project is an earlier meeting project.
type Project = project

type earlier struct {
	ID, Title, When string
	Attendees       []string
	Points          []point
	Decisions       []string
	Actions         []action
	Open            []string
	Projects        []project
}

// Earlier is one earlier meeting's minutes in the prompt input.
type Earlier = earlier

type systemData struct {
	Owner, Assistant, Today, Language string
	EarlierAvailable, Captions        bool
}

// SystemData is the meeting/answer system prompt data.
type SystemData = systemData

type inputData struct {
	Title, Language   string
	Calendar          *Calendar
	Lines             []Line
	Asks              []QA
	Photos            []Photo
	EarlierAvailable  bool
	Earlier           []Earlier
	Question, HeardAt string
	Heard             []Line
}

// InputData is the meeting/answer_input data.
type InputData = inputData

// RenderSystem renders meeting/answer.
func RenderSystem(d SystemData) string {
	var b bytes.Buffer
	if err := systemTmpl.Execute(&b, d); err != nil {
		return ""
	}
	return b.String()
}

// RenderInput renders meeting/answer_input.
func RenderInput(d InputData) string {
	var b bytes.Buffer
	if err := inputTmpl.Execute(&b, d); err != nil {
		return ""
	}
	return b.String()
}
