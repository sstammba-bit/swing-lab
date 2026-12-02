// Package schema describes connector settings and load parameters as
// fields, so the UI can render a form for any connector without knowing
// it (requirements §9: a new connector needs no UI change).
package schema

import "strings"

type Kind string

const (
	Text     Kind = "text"
	TextArea Kind = "textarea"
	Number   Kind = "number"
	Select   Kind = "select"
	Secret   Kind = "secret" // stored encrypted, never shown again
	Column   Kind = "column" // a select filled from the source's column headers
	Date     Kind = "date"
)

type Option struct{ Value, Label string }

type Field struct {
	Name     string
	Label    string
	Kind     Kind
	Options  []Option
	Default  string
	Help     string
	Required bool
	Group    string // heading the field is shown under
}

// Values are submitted settings or parameters by field name.
type Values map[string]string

func (v Values) Get(name string) string { return strings.TrimSpace(v[name]) }

// Opts builds options whose value and label are the same.
func Opts(vals ...string) []Option {
	out := make([]Option, len(vals))
	for i, s := range vals {
		out[i] = Option{s, s}
	}
	return out
}

// WithDefaults fills empty values from the fields' defaults.
func WithDefaults(fields []Field, v Values) Values {
	out := Values{}
	for k, val := range v {
		out[k] = val
	}
	for _, f := range fields {
		if out.Get(f.Name) == "" && f.Default != "" {
			out[f.Name] = f.Default
		}
	}
	return out
}

// Pick keeps only the values of the given fields (secrets excluded), so
// unrelated form inputs never end up in stored settings.
func Pick(fields []Field, v Values) Values {
	out := Values{}
	for _, f := range fields {
		if f.Kind == Secret {
			continue
		}
		if s := v.Get(f.Name); s != "" {
			out[f.Name] = s
		}
	}
	return out
}

// O builds one option.
func O(value, label string) Option { return Option{Value: value, Label: label} }
