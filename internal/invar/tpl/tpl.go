// Package tpl provides template rendering and identifier case/plural helpers
// used by PatternPack scaffolding and path expansion.
package tpl

import (
	"bytes"
	"fmt"
	"strings"
	"text/template"
	"unicode"
)

// FuncMap returns template helper functions available inside .tmpl files.
func FuncMap() template.FuncMap {
	return template.FuncMap{
		"snake":       ToSnake,
		"pascal":      ToPascal,
		"camel":       ToCamel,
		"kebab":       ToKebab,
		"lower":       ToFlatLower,
		"upper":       strings.ToUpper,
		"plural":      ToPlural,
		"pluralLower": func(s string) string { return ToPlural(ToFlatLower(s)) },
	}
}

// Validate checks template syntax without executing template actions.
func Validate(name, src string) error {
	_, err := parse(name, src)
	return err
}

func parse(name, src string) (*template.Template, error) {
	t, err := template.New(name).Option("missingkey=error").Funcs(FuncMap()).Parse(src)
	if err != nil {
		return nil, fmt.Errorf("parse template %s: %w", name, err)
	}
	return t, nil
}

// Render executes a Go text/template with FuncMap() and strict missingkey=error.
func Render(name, src string, data map[string]any) ([]byte, error) {
	enriched := EnrichParams(data)
	t, err := parse(name, src)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, enriched); err != nil {
		return nil, fmt.Errorf("execute template %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// ExpandPlaceholders expands ${var} placeholders in path/glob strings using enriched params.
func ExpandPlaceholders(pattern string, params map[string]any) string {
	enriched := EnrichParams(params)
	out := pattern
	for k, v := range enriched {
		if str, ok := v.(string); ok {
			out = strings.ReplaceAll(out, "${"+k+"}", str)
		}
	}
	return out
}

// EnrichParams adds derived case/plural keys (e.g. kind -> kind_snake, kind_lower, kind_plural, kind_camel, kind_pascal)
// for every string parameter so templates and path patterns stay concise.
func EnrichParams(params map[string]any) map[string]any {
	out := make(map[string]any, len(params)*6)
	for k, v := range params {
		out[k] = v
		if s, ok := v.(string); ok && s != "" {
			out[k+"_snake"] = ToSnake(s)
			out[k+"_pascal"] = ToPascal(s)
			out[k+"_camel"] = ToCamel(s)
			out[k+"_kebab"] = ToKebab(s)
			out[k+"_lower"] = ToFlatLower(s)
			out[k+"_plural"] = ToPlural(ToFlatLower(s))
			out[k+"_plural_snake"] = ToPlural(ToSnake(s))
			out[k+"_plural_pascal"] = ToPlural(ToPascal(s))
		}
	}
	return out
}

func splitWords(s string) []string {
	var words []string
	var cur []rune
	runes := []rune(s)
	for i, r := range runes {
		if r == '_' || r == '-' || r == ' ' || r == '/' || r == '.' {
			if len(cur) > 0 {
				words = append(words, string(cur))
				cur = nil
			}
			continue
		}
		if i > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				if len(cur) > 0 {
					words = append(words, string(cur))
					cur = nil
				}
			}
		}
		cur = append(cur, unicode.ToLower(r))
	}
	if len(cur) > 0 {
		words = append(words, string(cur))
	}
	return words
}

// ToSnake converts "WarmPool" or "warm-pool" into "warm_pool".
func ToSnake(s string) string {
	return strings.Join(splitWords(s), "_")
}

// ToKebab converts "WarmPool" or "warm_pool" into "warm-pool".
func ToKebab(s string) string {
	return strings.Join(splitWords(s), "-")
}

// ToFlatLower converts "WarmPool" or "warm_pool" into "warmpool".
func ToFlatLower(s string) string {
	return strings.Join(splitWords(s), "")
}

// ToPascal converts "warm_pool" or "warm-pool" into "WarmPool".
func ToPascal(s string) string {
	words := splitWords(s)
	var b strings.Builder
	for _, w := range words {
		if w == "" {
			continue
		}
		runes := []rune(w)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}

// ToCamel converts "warm_pool" or "WarmPool" into "warmPool".
func ToCamel(s string) string {
	p := ToPascal(s)
	if p == "" {
		return ""
	}
	runes := []rune(p)
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}

// ToPlural applies standard English pluralization rules for API resource names.
func ToPlural(s string) string {
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "status"),
		strings.HasSuffix(lower, "class"),
		strings.HasSuffix(lower, "bus"),
		strings.HasSuffix(lower, "match"),
		strings.HasSuffix(lower, "box"),
		strings.HasSuffix(lower, "ch"),
		strings.HasSuffix(lower, "sh"),
		strings.HasSuffix(lower, "x"):
		return s + "es"
	case strings.HasSuffix(lower, "y") && len(lower) >= 2 && !isVowel(rune(lower[len(lower)-2])):
		return s[:len(s)-1] + "ies"
	case strings.HasSuffix(lower, "s"):
		return s
	default:
		return s + "s"
	}
}

func isVowel(r rune) bool {
	switch unicode.ToLower(r) {
	case 'a', 'e', 'i', 'o', 'u':
		return true
	default:
		return false
	}
}
