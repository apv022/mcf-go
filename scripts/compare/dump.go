//go:build ignore

// Prints one JSON line per package or answer: what this library makes of it.
//
//	go run scripts/compare/dump.go packages < LIST     one path per line
//	go run scripts/compare/dump.go answers < QUESTIONS  one {"question", "response"} per line
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"

	mcf "github.com/apv022/mcf-go"
)

type line struct {
	Input  string          `json:"input"`
	Valid  bool            `json:"valid"`
	Codes  []string        `json:"codes"`
	Shown  []string        `json:"shown"`
	Model  *mcf.Package    `json:"model,omitempty"`
	Crash  string          `json:"crash,omitempty"`
	Answer *mcf.Evaluation `json:"answer,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func main() {
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	out := json.NewEncoder(os.Stdout)
	out.SetEscapeHTML(false)
	for {
		text, err := in.ReadString('\n')
		if err != nil {
			return
		}
		text = text[:len(text)-1]
		if os.Args[1] == "answers" {
			_ = out.Encode(answer(text))
		} else {
			_ = out.Encode(inspect(text))
		}
	}
}

func inspect(name string) (l line) {
	l = line{Input: name, Codes: []string{}}
	defer func() {
		if problem := recover(); problem != nil {
			l.Crash = fmt.Sprint(problem)
		}
	}()
	src, err := mcf.OpenFile(name)
	if err != nil {
		l.Crash = err.Error()
		return l
	}
	defer src.Close()
	result, err := mcf.Parse(context.Background(), src, mcf.Options{})
	if err != nil {
		l.Crash = err.Error()
		return l
	}
	l.Valid, l.Model = result.Valid, result.Package
	for _, d := range result.Diagnostics {
		if d.Severity == mcf.SeverityError {
			l.Codes = append(l.Codes, d.Code)
			l.Shown = append(l.Shown, d.String())
		}
	}
	return l
}

func answer(text string) (l line) {
	var item struct {
		Question mcf.Question
		Response json.RawMessage
	}
	if err := json.Unmarshal([]byte(text), &item); err != nil {
		return line{Error: err.Error()}
	}
	result, err := mcf.Evaluate(&item.Question, item.Response)
	if err != nil {
		return line{Error: err.Error()}
	}
	return line{Answer: &result}
}
