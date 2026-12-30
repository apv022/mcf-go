package expr

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func compile(t testing.TB, names *Names, source any, options Options) *Expression {
	t.Helper()
	x, err := names.Compile(source, options)
	if err != nil {
		t.Fatalf("%v: %v", source, err)
	}
	return x
}

func TestLocalsAndCalls(t *testing.T) {
	names := NewNames()
	a, _ := names.Declare("a", Number, false)
	for _, d := range []struct {
		name, source string
		arguments    []string
	}{
		{"f", "x + 10*y", []string{"x", "y"}},
		{"g", "f(f(x, 1), sum(i, 1, 3, f(i, x)))", []string{"x"}},
		{"twice", "2*a", nil},
		{"h", "twice + f(x, twice)", []string{"x"}},
	} {
		if err := names.Define(d.name, d.arguments, d.source); err != nil {
			t.Fatal(err)
		}
	}
	e := names.Evaluator()
	e.Set(a, 3)
	for source, want := range map[string]float64{
		"f(1, 2)": 21, "f(f(1, 2), f(3, 4))": 21 + 430, "g(2)": 2 + 10 + 10*(6+60),
		"h(1)": 6 + 1 + 60, "sum(i, 1, 2, f(i, sum(j, 1, 2, f(j, i))))": 1 + 10*23 + 2 + 10*43,
		"max(f(1, 1), f(0, 1), sum(i, 1, 3, i))": 11, "clamp(f(1, 0), f(2, 0), f(3, 0))": 2,
		"sum(i, 2^53, 2^53, 1)": 1, "product(i, 2^53 - 1, 2^53, 2)": 4,
	} {
		if got := e.Number(compile(t, names, source, Options{})); got != want {
			t.Errorf("%s = %v, want %v", source, got, want)
		}
	}
	x := compile(t, names, "p + 10*q + sum(p, 1, 2, p*q)", Options{Locals: []string{"p", "q"}})
	if got := e.Number(x, 1, 2); got != 27 {
		t.Errorf("locals: %v", got)
	}
}

func TestVolatile(t *testing.T) {
	names := NewNames()
	a, _ := names.Declare("a", Number, false)
	now, _ := names.Declare("t", Number, true)
	_ = names.Define("still", nil, "a^2")
	_ = names.Define("moving", nil, "still*t")
	_ = names.Define("f", []string{"x"}, "x*moving")
	x := compile(t, names, "f(2)", Options{})
	if !x.Volatile() || compile(t, names, "still", Options{}).Volatile() {
		t.Error("volatile is not tracked through definitions")
	}
	e := names.Evaluator()
	if got := e.Number(x); got == got {
		t.Errorf("unset variables gave %v", got)
	}
	e.Set(a, 3)
	e.Set(now, 1)
	first := e.Number(x)
	e.Set(now, 2)
	second := e.Number(x)
	e.Set(a, 1)
	if third := e.Number(x); first != 18 || second != 36 || third != 4 {
		t.Errorf("got %v, %v, %v", first, second, third)
	}
	for _, source := range []string{"t", "moving", "f(1)", "still + moving"} {
		if _, err := names.Compile(source, Options{Static: true}); err == nil {
			t.Errorf("%s was accepted without time", source)
		}
	}
	_ = names.DeclareBroken("bad")
	var fault *Error
	if _, err := names.Compile("a + bad", Options{}); !errors.As(err, &fault) || !fault.Dependent {
		t.Errorf("a broken name gave %v", err)
	}
}

// A definition without arguments has its own budget and is evaluated once.
func TestBudget(t *testing.T) {
	names := NewNames()
	_ = names.Define("heavy", nil, "sum(i, 1, 9000, sum(j, 1, 35, i*j))")
	_ = names.Define("over", nil, "sum(i, 1, 10000, sum(j, 1, 40, i*j))")
	_ = names.Define("flag", nil, "over > 0")
	e := names.Evaluator()
	if got := e.Number(compile(t, names, "heavy", Options{})); got != 40504500*630 || e.LimitReached {
		t.Errorf("within the budget: %v, %v", got, e.LimitReached)
	}
	if got := e.Number(compile(t, names, "over", Options{})); got == got || !e.LimitReached {
		t.Errorf("over the budget: %v", got)
	}
	if e.Boolean(compile(t, names, "flag", Options{})) {
		t.Error("a comparison with undefined is true")
	}
	if e.Operations > 4*MaxOperations {
		t.Errorf("%d operations", e.Operations)
	}
	// Doubling functions would cost 2^63 operations.
	previous := "x + 1"
	for _, name := range strings.Fields(strings.Repeat("d", 1) + " " + "da daa daaa daaaa daaaaa daaaaaa daaaaaaa daaaaaaaa daaaaaaaaa daaaaaaaaaa daaaaaaaaaaa daaaaaaaaaaaa daaaaaaaaaaaaa daaaaaaaaaaaaaa daaaaaaaaaaaaaaa daaaaaaaaaaaaaaaa daaaaaaaaaaaaaaaaa daaaaaaaaaaaaaaaaaa daaaaaaaaaaaaaaaaaaa daaaaaaaaaaaaaaaaaaaa") {
		if err := names.Define(name, []string{"x"}, previous); err != nil {
			t.Fatal(err)
		}
		previous = name + "(x) + " + name + "(x)"
	}
	e = names.Evaluator()
	start := time.Now()
	if got := e.Number(compile(t, names, strings.ReplaceAll(previous, "(x)", "(1)"), Options{})); got == got || !e.LimitReached {
		t.Errorf("got %v", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("the budget did not stop the evaluation in time")
	}
}

func TestMessages(t *testing.T) {
	names := NewNames()
	_, _ = names.Declare("x", Number, false)
	for source, want := range map[string]string{
		"log(x)": "write ln or log10", "x = 2": "==", "x**2": `"^"`, "2x": `"*"`, "0 < x < 1": "chained", "1,5": "decimal point",
		"sin + 1": "arguments in parentheses", "(x": `expected ")"`, "x)": "no opening", "\\frac": "TeX",
		"sum(sin, 1, 2, 3)": "index", "x(2)": "not a function", "if(x, 1, 2)": "boolean is needed", "$": "not part",
	} {
		_, err := names.Compile(source, Options{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", source, err, want)
		}
	}
}

func FuzzCompile(f *testing.F) {
	for _, seed := range []string{"1 + 2*x^-2", "sum(i, 1, count(d), cell(d, v, i))", "if(on and x < 1, f(x), -x)", "2x(x+1)π", "not not on", "1e5e", ".5.5", "min(1,2,3)<=clamp(1,2,3)"} {
		f.Add(seed, true)
		f.Add(seed, false)
	}
	f.Fuzz(func(t *testing.T, source string, learner bool) {
		names := NewNames()
		x, _ := names.Declare("x", Number, false)
		on, _ := names.Declare("on", Boolean, true)
		_ = names.DeclareDataset("d", &Dataset{Columns: []string{"u", "v"}, Rows: [][]float64{{1, 2}, {3, math.NaN()}}})
		_ = names.Define("f", []string{"a"}, "a*x + 1")
		compiled, err := names.Compile(source, Options{Learner: learner, Locals: []string{"y"}})
		if err != nil {
			var fault *Error
			if !errors.As(err, &fault) || fault.Message == "" || fault.Offset < 0 || !learner && fault.Offset > len(source) {
				t.Fatalf("%q: %#v", source, err)
			}
			return
		}
		e := names.Evaluator()
		for _, value := range []float64{0, 2, -1.5, math.NaN()} {
			e.Set(x, value)
			e.SetBoolean(on, value > 0)
			got := e.Number(compiled, value)
			if math.IsInf(got, 0) || compiled.Type() == Boolean && got != 0 && got != 1 {
				t.Fatalf("%q gave %v", source, got)
			}
			if again := e.Number(compiled, value); again != got && got == got {
				t.Fatalf("%q gave %v, then %v", source, got, again)
			}
		}
		if e.Operations > 8*4*MaxOperations {
			t.Fatalf("%q took %d operations", source, e.Operations)
		}
	})
}

func BenchmarkSum(b *testing.B) {
	names := NewNames()
	x, _ := names.Declare("x", Number, false)
	source, _ := names.Compile("sum(i, 1, 10000, sin(i*x)/i)", Options{})
	e := names.Evaluator()
	e.Set(x, 0.3)
	for b.Loop() {
		e.Number(source)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(e.Operations), "ns/op-node")
}

func TestRoundedProductIsFinite(t *testing.T) {
	names := NewNames()
	a, _ := names.Declare("a", Number, false)
	product := compile(t, names, "a*a", Options{})
	e := names.Evaluator()
	e.Set(a, 0.1)
	if got, want := e.Number(product), float64(0.1)*float64(0.1); got != want {
		t.Fatalf("rounded product = %v, want %v", got, want)
	}
	e.Set(a, math.MaxFloat64)
	if !math.IsNaN(e.Number(product)) {
		t.Fatal("overflow must be undefined")
	}
}
