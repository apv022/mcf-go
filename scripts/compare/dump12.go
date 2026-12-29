//go:build ignore

// Answers one JSON request per line about MCF 1.2-rc.1; compare12.py describes them.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	mcf "github.com/apv022/mcf-go"
	"github.com/apv022/mcf-go/expr"
)

type request struct {
	Op, Package, Question, Source, Output string
	Learner                               bool
	Values                                map[string]float64
	Response                              json.RawMessage
}

type reply map[string]any

var parsed = map[string]*mcf.Result{}

func parse(name string) *mcf.Result {
	if parsed[name] == nil {
		src, err := mcf.OpenFile(name)
		if err != nil {
			panic(err)
		}
		defer src.Close()
		if parsed[name], err = mcf.Parse(context.Background(), src, mcf.Options{}); err != nil {
			panic(err)
		}
	}
	return parsed[name]
}

func main() {
	in, out := bufio.NewReaderSize(os.Stdin, 1<<20), json.NewEncoder(os.Stdout)
	for {
		text, err := in.ReadBytes('\n')
		if err != nil {
			return
		}
		var r request
		if err := json.Unmarshal(text, &r); err != nil {
			panic(err)
		}
		if err := out.Encode(answer(r)); err != nil {
			panic(err)
		}
	}
}

func answer(r request) (out reply) {
	defer func() {
		if problem := recover(); problem != nil {
			out = reply{"crash": fmt.Sprint(problem)}
		}
	}()
	switch r.Op {
	case "package":
		result := parse(r.Package)
		codes, shown := []string{}, []string{}
		for _, d := range result.Diagnostics {
			if d.Severity == mcf.SeverityError {
				codes, shown = append(codes, d.Code), append(shown, d.String())
			}
		}
		out = reply{"valid": result.Valid, "codes": codes, "shown": shown}
		if result.Valid {
			types, features := result.Package.Features()
			out["features"], out["model"] = [][]string{types, features}, result.Package
		}
		return out
	case "judge":
		p := parse(r.Package).Package
		var found *mcf.Question
		look := func(q *mcf.Question) {
			if q != nil && q.ID == r.Question {
				found = q
			}
		}
		for i := range p.Questions {
			look(&p.Questions[i])
		}
		for _, lesson := range p.AllLessons() {
			for i := range lesson.Activities {
				for j := range lesson.Activities[i].Questions {
					look(&lesson.Activities[i].Questions[j])
				}
			}
		}
		j := mcf.Judge(found, r.Response)
		return reply{"status": j.Status, "fraction": j.Fraction, "feedback": j.Feedback, "shown": j.Problem}
	case "expression":
		names := expr.NewNames()
		variables := map[string]expr.Variable{}
		for name := range r.Values {
			v, err := names.Declare(name, expr.Number, false)
			if err != nil {
				panic(err)
			}
			variables[name] = v
		}
		x, err := names.Compile(r.Source, expr.Options{Learner: r.Learner})
		if err != nil {
			var problem *expr.Error
			errors.As(err, &problem)
			return reply{"error": map[bool]string{true: "limit", false: "invalid"}[problem.Limit], "shown": err.Error()}
		}
		e := names.Evaluator()
		for name, v := range variables {
			e.Set(v, r.Values[name])
		}
		v := e.Number(x)
		switch {
		case x.Type() == expr.Boolean:
			return reply{"value": v == 1}
		case v != v:
			return reply{"value": nil}
		}
		return reply{"value": v}
	case "downlevel":
		src, err := mcf.OpenFile(r.Package)
		if err != nil {
			panic(err)
		}
		defer src.Close()
		files, err := src.FS(context.Background(), mcf.Limits{})
		if err != nil {
			panic(err)
		}
		done, err := mcf.Downlevel(context.Background(), parse(r.Package).Package, files, mcf.DownlevelOptions{})
		if err != nil {
			panic(err)
		}
		if err := os.CopyFS(r.Output, files); err != nil {
			panic(err)
		}
		for name, data := range done.Files {
			target := filepath.Join(r.Output, filepath.FromSlash(name))
			if err := os.WriteFile(target, data, 0o644); err != nil {
				panic(err)
			}
		}
		return reply{"report": done.Report}
	}
	panic("unknown request " + r.Op)
}
