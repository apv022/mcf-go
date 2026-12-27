package mcf

import (
	"regexp"
	"strings"
)

var idExpression = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

// pathProblem returns the diagnostic code for an unsafe package path (MCF 1.1
// section 5.2), or "" when the path is acceptable.
func pathProblem(p string) string {
	segments := strings.Split(p, "/")
	for _, segment := range segments {
		if segment == ".." {
			return "MCF_PATH_TRAVERSAL"
		}
	}
	if strings.ContainsAny(p, "\\\x00") || hasDrive(p) {
		return "MCF_PATH_INVALID"
	}
	for _, segment := range segments {
		if segment == "" || segment == "." {
			return "MCF_PATH_INVALID"
		}
	}
	return ""
}

// hasDrive reports a Windows drive prefix such as "C:/" or "C:x".
func hasDrive(p string) bool {
	return len(p) >= 2 && p[1] == ':' && (p[0]|0x20) >= 'a' && (p[0]|0x20) <= 'z'
}

// grandfathered lists the RFC 5646 tags that predate the grammar.
var grandfathered = map[string]bool{
	"art-lojban": true, "cel-gaulish": true, "en-gb-oed": true, "i-ami": true,
	"i-bnn": true, "i-default": true, "i-enochian": true, "i-hak": true,
	"i-klingon": true, "i-lux": true, "i-mingo": true, "i-navajo": true,
	"i-pwn": true, "i-tao": true, "i-tay": true, "i-tsu": true, "no-bok": true,
	"no-nyn": true, "sgn-be-fr": true, "sgn-be-nl": true, "sgn-ch-de": true,
	"zh-guoyu": true, "zh-hakka": true, "zh-min": true, "zh-min-nan": true,
	"zh-xiang": true,
}

// validLanguage reports whether tag is well-formed under RFC 5646 section 2.1.
// It checks grammar and repetition, not the subtag registry.
func validLanguage(tag string) bool {
	tag = strings.ToLower(tag)
	if grandfathered[tag] {
		return true
	}
	parts := strings.Split(tag, "-")
	for _, part := range parts {
		if len(part) < 1 || len(part) > 8 || !isAlphanumeric(part) {
			return false
		}
	}
	at := 0
	next := func(ok func(string) bool) bool {
		if at < len(parts) && ok(parts[at]) {
			at++
			return true
		}
		return false
	}
	alpha := func(low, high int) func(string) bool {
		return func(s string) bool { return len(s) >= low && len(s) <= high && isAlpha(s) }
	}
	if parts[0] != "x" {
		if !next(alpha(2, 8)) {
			return false
		}
		if len(parts[0]) <= 3 {
			for i := 0; i < 3 && next(alpha(3, 3)); i++ {
			}
		}
		next(alpha(4, 4))
		next(func(s string) bool { return len(s) == 2 && isAlpha(s) || len(s) == 3 && isDigits(s) })
		seen := map[string]bool{}
		for next(func(s string) bool { return len(s) >= 5 || len(s) == 4 && isDigits(s[:1]) }) {
			if seen[parts[at-1]] {
				return false
			}
			seen[parts[at-1]] = true
		}
		for next(func(s string) bool { return len(s) == 1 && s != "x" }) {
			if seen[parts[at-1]] {
				return false
			}
			seen[parts[at-1]] = true
			if !next(func(s string) bool { return len(s) >= 2 }) {
				return false
			}
			for next(func(s string) bool { return len(s) >= 2 }) {
			}
		}
	}
	if next(func(s string) bool { return s == "x" }) {
		private := len(parts) > at
		at = len(parts)
		return private
	}
	return at == len(parts)
}

func isAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isAlphanumeric(s string) bool {
	for i := 0; i < len(s); i++ {
		if !(s[i] >= 'a' && s[i] <= 'z' || s[i] >= '0' && s[i] <= '9') {
			return false
		}
	}
	return true
}
