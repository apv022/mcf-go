package expr

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type op uint8

const (
	opNumber op = iota
	opVariable
	opLocal
	opDefinition
	opFunction
	opNegate
	opPlus
	opAdd
	opSubtract
	opMultiply
	opDivide
	opPower
	opLess
	opLessEqual
	opGreater
	opGreaterEqual
	opEqual
	opNotEqual
	opNot
	opAnd
	opOr
	opIf
	opCall1
	opCall2
	opClamp
	opFold
	opSum
	opProduct
	opCount
	opCell
)

type node struct {
	op      op
	typ     Type
	value   float64
	slot    int // variable, local, first free local, or column
	a, b, c *node
	args    []*node
	fn      *function
	def     *definition
	data    *Dataset
}

type tokenKind uint8

const (
	tokenEnd tokenKind = iota
	tokenNumber
	tokenName
	tokenOperator
)

type token struct {
	kind   tokenKind
	text   string
	value  float64
	offset int
}

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

type parser struct {
	names    *Names
	options  Options
	source   string
	at       int // start of the next token to read
	token    token
	locals   []string
	open     int
	nodes    int
	frame    int
	volatile bool
}

// Compile checks an expression. Source is a string, or a float64 or bool as a
// YAML scalar gives it. The error is an [*Error].
func (n *Names) Compile(source any, options Options) (*Expression, error) {
	root := &node{op: opNumber}
	switch source := source.(type) {
	case float64:
		root.value = finite(source)
	case bool:
		root.value, root.typ = truth(source), Boolean
	case string:
		return n.compile(source, options)
	default:
		return nil, &Error{Message: "an expression is a number, a boolean or a string"}
	}
	return &Expression{root: root, typ: root.typ, locals: len(options.Locals), frame: len(options.Locals)}, nil
}

// learnerSigns are the signs that learners may type for an operator or pi.
var learnerSigns = strings.NewReplacer("\u2212", "-", "\u00d7", "*", "\u00b7", "*", "\u22c5", "*", "\u00f7", "/", "\u03c0", " pi ")

func (n *Names) compile(source string, options Options) (x *Expression, err error) {
	if utf8.RuneCountInString(source) > MaxCharacters {
		return nil, &Error{Limit: true, Message: fmt.Sprintf("the expression has more than %d characters", MaxCharacters)}
	}
	if options.Learner {
		source = learnerSigns.Replace(source)
	}
	p := &parser{names: n, options: options, source: source, locals: append([]string(nil), options.Locals...), frame: len(options.Locals)}
	defer func() {
		if failure := recover(); failure != nil {
			fault, ok := failure.(*Error)
			if !ok {
				panic(failure)
			}
			x, err = nil, fault
		}
	}()
	p.next()
	if p.token.kind == tokenEnd {
		p.fail("the expression is empty")
	}
	root := p.expression()
	if p.token.kind != tokenEnd {
		p.failTrailing()
	}
	if options.Learner {
		p.want(root, Number, 0)
	}
	return &Expression{root: root, typ: root.typ, volatile: p.volatile, locals: len(options.Locals), frame: p.frame}, nil
}

func (p *parser) failAt(offset int, format string, args ...any) {
	panic(&Error{Offset: offset, Message: fmt.Sprintf(format, args...)})
}

func (p *parser) fail(format string, args ...any) { p.failAt(p.token.offset, format, args...) }

func (p *parser) describe() string {
	if p.token.kind == tokenEnd {
		return "the end"
	}
	return strconv.Quote(p.token.text)
}

// failTrailing explains why an expression does not go on after its end.
func (p *parser) failTrailing() {
	switch {
	case p.is(")"):
		p.fail("a closing parenthesis has no opening one")
	case p.is(","):
		p.fail("a comma is allowed only between arguments; write a decimal point as \".\"")
	case p.isRelation():
		p.fail("comparisons cannot be chained; join two with \"and\"")
	case p.options.Learner && p.token.kind == tokenNumber:
		p.fail("write a factor in front of %s, or an operator between them", p.describe())
	}
	p.fail("an operator is missing before %s; write a product with \"*\"", p.describe())
}

// next reads one token. The longest one is taken.
func (p *parser) next() {
	s := p.source
	for p.at < len(s) && (s[p.at] == ' ' || s[p.at] == '\t' || s[p.at] == '\r' || s[p.at] == '\n') {
		p.at++
	}
	start := p.at
	p.token = token{offset: start}
	if start == len(s) {
		return
	}
	digits := func(i int) int {
		for i < len(s) && isDigit(s[i]) {
			i++
		}
		return i
	}
	switch c := s[start]; {
	case isLetter(c):
		end := start + 1
		for end < len(s) && (isLetter(s[end]) || isDigit(s[end]) || s[end] == '_') {
			end++
		}
		p.token.kind, p.token.text, p.at = tokenName, s[start:end], end
		if end-start > MaxNameLength {
			p.fail("a name has at most %d characters", MaxNameLength)
		}
		return
	case isDigit(c) || c == '.' && start+1 < len(s) && isDigit(s[start+1]):
		end := digits(start)
		if end < len(s) && s[end] == '.' {
			end = digits(end + 1)
		}
		if end < len(s) && s[end]|0x20 == 'e' {
			sign := end + 1
			if sign < len(s) && (s[sign] == '+' || s[sign] == '-') {
				sign++
			}
			if exponent := digits(sign); exponent > sign {
				end = exponent
			}
		}
		value, err := strconv.ParseFloat(s[start:end], 64)
		p.token.kind, p.token.text, p.token.value, p.at = tokenNumber, s[start:end], value, end
		if err != nil {
			p.fail("the number %s is too large", p.token.text)
		}
		return
	}
	size := 1
	if start+1 < len(s) && s[start+1] == '=' && strings.IndexByte("<>=!", s[start]) >= 0 {
		size = 2
	} else if strings.IndexByte("+-*/^(),<>", s[start]) < 0 {
		_, size = utf8.DecodeRuneInString(s[start:])
		p.token.text = s[start : start+size]
		switch p.token.text {
		case "=":
			p.fail("\"=\" is not an operator; compare with \"==\"")
		case "\\":
			p.fail("TeX is not understood here; write sqrt(x), x/2 or x^2")
		case "|":
			p.fail("write abs(x) for an absolute value")
		}
		p.fail("the character %s is not part of the language", p.describe())
	}
	p.token.kind, p.token.text, p.at = tokenOperator, s[start:start+size], start+size
}

func (p *parser) is(operator string) bool {
	return p.token.kind == tokenOperator && p.token.text == operator
}

func (p *parser) isWord(word string) bool {
	return p.token.kind == tokenName && p.token.text == word
}

func (p *parser) expect(operator string) {
	if !p.is(operator) {
		p.fail("expected %q, found %s", operator, p.describe())
	}
	p.next()
}

// add counts a node.
func (p *parser) add(n *node) *node {
	if p.nodes++; p.nodes > MaxNodes {
		panic(&Error{Limit: true, Offset: p.token.offset, Message: fmt.Sprintf("the expression has more than %d nodes", MaxNodes)})
	}
	return n
}

func (p *parser) want(n *node, t Type, offset int) *node {
	if n.typ != t {
		p.failAt(offset, "a %s is needed here, not a %s", t, n.typ)
	}
	return n
}

func (p *parser) binary(op op, result, operands Type, left *node, leftAt int, right func() *node) *node {
	p.want(left, operands, leftAt)
	p.next()
	at := p.token.offset
	n := &node{op: op, typ: result, a: left}
	n.b = p.want(right(), operands, at)
	return p.add(n)
}

func (p *parser) expression() *node {
	at := p.token.offset
	n := p.conjunction()
	for p.isWord("or") {
		n = p.binary(opOr, Boolean, Boolean, n, at, p.conjunction)
	}
	return n
}

func (p *parser) conjunction() *node {
	at := p.token.offset
	n := p.negation()
	for p.isWord("and") {
		n = p.binary(opAnd, Boolean, Boolean, n, at, p.negation)
	}
	return n
}

func (p *parser) negation() *node {
	if !p.isWord("not") {
		return p.comparison()
	}
	p.next()
	at := p.token.offset
	return p.add(&node{op: opNot, typ: Boolean, a: p.want(p.negation(), Boolean, at)})
}

var relations = map[string]op{"<": opLess, "<=": opLessEqual, ">": opGreater, ">=": opGreaterEqual, "==": opEqual, "!=": opNotEqual}

func (p *parser) isRelation() bool {
	_, ok := relations[p.token.text]
	return ok && p.token.kind == tokenOperator
}

func (p *parser) comparison() *node {
	at := p.token.offset
	n := p.additive()
	if p.isRelation() {
		n = p.binary(relations[p.token.text], Boolean, Number, n, at, p.additive)
	}
	return n
}

func (p *parser) additive() *node {
	at := p.token.offset
	n := p.term()
	for {
		switch {
		case p.is("+"):
			n = p.binary(opAdd, Number, Number, n, at, p.term)
		case p.is("-"):
			n = p.binary(opSubtract, Number, Number, n, at, p.term)
		default:
			return n
		}
	}
}

func (p *parser) term() *node {
	at := p.token.offset
	n := p.unary()
	for {
		switch {
		case p.is("*"):
			n = p.binary(opMultiply, Number, Number, n, at, p.unary)
		case p.is("/"):
			n = p.binary(opDivide, Number, Number, n, at, p.unary)
		case p.options.Learner && (p.is("(") || p.token.kind == tokenName && !p.isWord("and") && !p.isWord("or") && !p.isWord("not")):
			p.want(n, Number, at)
			right := p.token.offset
			n = p.add(&node{op: opMultiply, a: n, b: p.want(p.power(), Number, right)})
		default:
			return n
		}
	}
}

// sign parses a unary sign whose operand is read by operand, or returns nil.
func (p *parser) sign(operand func() *node) *node {
	n := &node{op: opNegate}
	if p.is("+") {
		n.op = opPlus
	} else if !p.is("-") {
		return nil
	}
	p.next()
	at := p.token.offset
	n.a = p.want(operand(), Number, at)
	return p.add(n)
}

func (p *parser) unary() *node {
	if n := p.sign(p.unary); n != nil {
		return n
	}
	return p.power()
}

func (p *parser) power() *node {
	at := p.token.offset
	n := p.primary()
	if p.is("^") {
		n = p.binary(opPower, Number, Number, n, at, p.exponent)
	}
	return n
}

func (p *parser) exponent() *node {
	if n := p.sign(p.exponent); n != nil {
		return n
	}
	return p.power()
}

func (p *parser) parenthesis() {
	if p.open++; p.open > MaxParentheses {
		panic(&Error{Limit: true, Offset: p.token.offset, Message: fmt.Sprintf("more than %d parentheses are open", MaxParentheses)})
	}
	p.expect("(")
}

func (p *parser) close() {
	p.expect(")")
	p.open--
}

func (p *parser) primary() *node {
	switch {
	case p.token.kind == tokenNumber:
		n := p.add(&node{op: opNumber, value: p.token.value})
		p.next()
		return n
	case p.is("("):
		p.parenthesis()
		n := p.expression()
		p.close()
		return n
	case p.token.kind == tokenName:
		return p.name()
	}
	if p.is("*") && p.at >= 2 && p.source[p.at-2] == '*' {
		p.fail("write a power with \"^\"")
	}
	p.fail("expected a value, found %s", p.describe())
	return nil
}

// local returns the innermost local name with this spelling, or -1.
func (p *parser) local(name string) int {
	for i := len(p.locals) - 1; i >= 0; i-- {
		if p.locals[i] == name {
			return i
		}
	}
	return -1
}

func (p *parser) name() *node {
	name, at := p.token.text, p.token.offset
	p.next()
	called := p.is("(")
	if p.options.Learner && called && !p.callable(name) {
		called = false // the parenthesis is a factor
	}
	if called {
		return p.call(name, at)
	}
	n := &node{op: opNumber}
	switch name {
	case "pi":
		n.value = 3.141592653589793
		return p.add(n)
	case "e":
		n.value = 2.718281828459045
		return p.add(n)
	case "true", "false":
		n.typ, n.value = Boolean, truth(name == "true")
		return p.add(n)
	}
	if slot := p.local(name); slot >= 0 {
		n.op, n.slot = opLocal, slot
		return p.add(n)
	}
	s := p.lookup(name, at)
	switch {
	case functions[name] != nil || s != nil && s.kind == symbolDefinition && s.def.arguments > 0:
		p.failAt(at, "the function %s needs its arguments in parentheses", name)
	case reserved[name]:
		p.failAt(at, "the word %q cannot stand here", name)
	case s == nil:
		p.failUnknown(name, at)
	case s.kind == symbolDataset:
		p.failAt(at, "%s is a dataset; read it with count(%s) or cell(%s, column, row)", name, name, name)
	case s.kind == symbolDefinition:
		n.op, n.typ, n.def, n.slot = opDefinition, s.typ, s.def, len(p.locals)
	default:
		n.op, n.typ, n.slot = opVariable, s.typ, s.slot
	}
	return p.add(n)
}

// callable reports whether a name before a parenthesis is a function.
func (p *parser) callable(name string) bool {
	if p.local(name) >= 0 {
		return false
	}
	switch name {
	case "if", "sum", "product", "count", "cell":
		return true
	case "pi", "e", "true", "false":
		return false
	}
	s := p.names.symbols[name]
	return functions[name] != nil || s == nil || s.kind != symbolVariable && !(s.kind == symbolDefinition && s.def.arguments == 0)
}

// lookup finds a declared name, or returns nil.
func (p *parser) lookup(name string, at int) *symbol {
	s := p.names.symbols[name]
	if s == nil {
		return nil
	}
	if s.kind == symbolBroken {
		panic(&Error{Offset: at, Dependent: true, Message: fmt.Sprintf("the declaration of %s has a fault", name)})
	}
	if s.volatile {
		if p.options.Static {
			p.failAt(at, "%s depends on time or a state, which has no value here", name)
		}
		p.volatile = true
	}
	return s
}

func (p *parser) failUnknown(name string, at int) {
	switch name {
	case "log":
		p.failAt(at, "log is not defined, because its base differs between fields; write ln or log10")
	case "Pi", "PI":
		p.failAt(at, "the name %q does not exist here; the constant is pi", name)
	}
	if p.options.Learner && len(name) > 1 {
		p.failAt(at, "the name %q does not exist here; write a product as x*y or x y", name)
	}
	p.failAt(at, "the name %q does not exist here", name)
}

// arguments parses the rest of a call and checks the number of its arguments.
func (p *parser) arguments(name string, at, count int, types ...Type) []*node {
	var list []*node
	depth := len(p.locals)
	p.parenthesis()
	if p.is(")") {
		p.fail("%s needs an argument", name)
	}
	for {
		start := p.token.offset
		arg := p.expression()
		if len(list) < len(types) {
			p.want(arg, types[len(list)], start)
		} else if len(types) == 0 {
			p.want(arg, Number, start)
		}
		list = append(list, arg)
		// The values that are ready stay on the stack while later ones are
		// computed. The empty name cannot be referred to.
		p.push("")
		if !p.is(",") {
			break
		}
		p.next()
	}
	p.locals = p.locals[:depth]
	p.close()
	if count < 0 && len(list) < 2 {
		p.failAt(at, "%s needs two or more arguments", name)
	}
	if count >= 0 && len(list) != count {
		p.failAt(at, "%s takes %d argument(s), not %d", name, count, len(list))
	}
	return list
}

func (p *parser) push(name string) {
	p.locals = append(p.locals, name)
	p.frame = max(p.frame, len(p.locals))
}

// bareName reads a name that is not evaluated.
func (p *parser) bareName(what string) (string, int) {
	if p.token.kind != tokenName {
		p.fail("expected the name of %s, found %s", what, p.describe())
	}
	name, at := p.token.text, p.token.offset
	p.next()
	return name, at
}

func (p *parser) dataset() *Dataset {
	name, at := p.bareName("a dataset")
	if s := p.lookup(name, at); s != nil && s.kind == symbolDataset && p.local(name) < 0 {
		return s.data
	}
	p.failAt(at, "there is no dataset %q", name)
	return nil
}

func (p *parser) call(name string, at int) *node {
	n := &node{}
	switch name {
	case "if":
		n.op, n.slot = opIf, len(p.locals)
		p.parenthesis()
		start := p.token.offset
		n.a = p.want(p.expression(), Boolean, start)
		p.expect(",")
		n.b = p.expression()
		p.expect(",")
		start = p.token.offset
		n.c = p.want(p.expression(), n.b.typ, start)
		p.close()
		n.typ = n.b.typ
		return p.add(n)
	case "sum", "product":
		n.op, n.slot = opSum, len(p.locals)
		if name == "product" {
			n.op = opProduct
		}
		p.parenthesis()
		index, start := p.bareName("an index")
		if !ValidName(index) {
			p.failAt(start, "%q cannot be used as an index", index)
		}
		p.expect(",")
		start = p.token.offset
		n.a = p.want(p.expression(), Number, start)
		p.expect(",")
		start = p.token.offset
		n.b = p.want(p.expression(), Number, start)
		p.expect(",")
		start = p.token.offset
		p.push(index)
		n.c = p.want(p.expression(), Number, start)
		p.locals = p.locals[:n.slot]
		p.close()
		return p.add(n)
	case "count":
		n.op = opCount
		p.parenthesis()
		n.data = p.dataset()
		p.close()
		return p.add(n)
	case "cell":
		n.op = opCell
		p.parenthesis()
		n.data = p.dataset()
		p.expect(",")
		column, start := p.bareName("a column")
		n.slot = -1
		for i, other := range n.data.Columns {
			if other == column {
				n.slot = i
			}
		}
		if n.slot < 0 {
			p.failAt(start, "the dataset has no column %q", column)
		}
		p.expect(",")
		start = p.token.offset
		n.a = p.want(p.expression(), Number, start)
		p.close()
		return p.add(n)
	}
	if fn := functions[name]; fn != nil {
		n.fn = fn
		list := p.arguments(name, at, fn.arguments)
		switch {
		case fn.arguments == 1:
			n.op, n.a = opCall1, list[0]
		case fn.arguments == 2:
			n.op, n.a, n.b = opCall2, list[0], list[1]
		case fn.arguments == 3:
			n.op, n.a, n.b, n.c = opClamp, list[0], list[1], list[2]
		default:
			n.op, n.args = opFold, list
		}
		return p.add(n)
	}
	var s *symbol
	if p.local(name) < 0 && !reserved[name] {
		s = p.lookup(name, at)
		if s == nil {
			p.failUnknown(name, at)
		}
	}
	if s == nil || s.kind != symbolDefinition || s.def.arguments == 0 {
		p.failAt(at, "%s is not a function; write a product with \"*\"", name)
	}
	n.op, n.typ, n.def, n.slot = opFunction, s.typ, s.def, len(p.locals)
	n.args = p.arguments(name, at, s.def.arguments)
	return p.add(n)
}
