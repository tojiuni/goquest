package vcs

import (
	"reflect"
	"testing"
)

func TestExtractTitleNames(t *testing.T) {
	cases := []struct {
		name  string
		texts []string
		want  []string
	}{
		{"branch plain", []string{"goq-vault-portforward"}, []string{"goq-vault-portforward"}},
		{"branch prefixed", []string{"feature/goq-vault-portforward"}, []string{"goq-vault-portforward"}},
		{"commit msg", []string{"fix login for goq-auth-bug and who-render"}, []string{"goq-auth-bug", "who-render"}},
		{"dedup across sources", []string{"goq-x", "did goq-x"}, []string{"goq-x"}},
		{"no hyphen -> none", []string{"goq", "main", "HEAD"}, nil},
		{"uppercase -> none", []string{"GOQ-FOO"}, nil}, // title_name is lowercase; a token needs a lowercase start + an internal hyphen
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ExtractTitleNames(c.texts...)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ExtractTitleNames(%v) = %v, want %v", c.texts, got, c.want)
			}
		})
	}
}

func TestExtractRefsTitleNames(t *testing.T) {
	cases := []struct {
		name  string
		texts []string
		want  []string
	}{
		{"refs line in body", []string{"fix things\n\nRefs: goq-foo"}, []string{"goq-foo"}},
		{"case and spacing", []string{"refs:goq-foo"}, []string{"goq-foo"}},
		{"not at line start", []string{"see Refs: goq-foo inline"}, nil},
		{"refs does not span lines", []string{"Refs:\ngoq-foo"}, nil},
		{"branch text ignored", []string{"feature/goq-foo"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ExtractRefsTitleNames(c.texts...)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ExtractRefsTitleNames(%q) = %v, want %v", c.texts, got, c.want)
			}
		})
	}
}

func TestExtractRefsTitleNamesListMarker(t *testing.T) {
	cases := []struct {
		name  string
		texts []string
		want  []string
	}{
		{"dash bullet", []string{"changes:\n- Refs: goq-foo"}, []string{"goq-foo"}},
		{"star bullet", []string{"* refs: goq-foo"}, []string{"goq-foo"}},
		{"plus bullet", []string{"+ Refs:goq-foo"}, []string{"goq-foo"}},
		{"ordered item", []string{"1. Refs: goq-foo"}, []string{"goq-foo"}},
		{"indented bullet", []string{"  - Refs: goq-foo"}, []string{"goq-foo"}},
		{"bullet mid-line stays unmatched", []string{"see - Refs: goq-foo"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ExtractRefsTitleNames(c.texts...)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ExtractRefsTitleNames(%q) = %v, want %v", c.texts, got, c.want)
			}
		})
	}
}
