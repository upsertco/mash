package action

import (
	"errors"
	"reflect"
	"testing"
)

func TestTemplateRefs(t *testing.T) {
	got := TemplateRefs("a {{template.x}} {{id}} {{ template.y }} {{template.x}}")
	if want := []string{"x", "y"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("refs = %v", got)
	}
	if got := TemplateRefs("echo {{id}}"); len(got) != 0 {
		t.Fatalf("refs = %v", got)
	}
}

func TestRenderFillsTemplateTexts(t *testing.T) {
	got, err := Render("printf %s {{template.x}}", sample, map[string]string{"x": "it's $(x)"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `printf %s 'it'\''s $(x)'`; got != want {
		t.Fatalf("got %q", got)
	}
}

func TestRenderMissingTemplateText(t *testing.T) {
	if _, err := Render("{{template.x}}", sample, nil); !errors.Is(err, ErrUnknownPlaceholder) {
		t.Fatalf("err = %v", err)
	}
}

func TestFindBadPlaceholderAcceptsTemplates(t *testing.T) {
	if bad, found := FindBadPlaceholder("echo {{template.agent}} {{template.my-t_2}}"); found {
		t.Fatalf("bad = %q", bad)
	}
	for _, in := range []string{"{{template.}}", "{{template.Bad}}", "{{template.a.b}}"} {
		if _, found := FindBadPlaceholder(in); !found {
			t.Fatalf("%s passed", in)
		}
	}
}

func TestTemplateEnv(t *testing.T) {
	got := TemplateEnv(map[string]string{"my-t": "x", "agent": "y"})
	if want := []string{"LINEAR_TEMPLATE_AGENT=y", "LINEAR_TEMPLATE_MY_T=x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %v", got)
	}
}
