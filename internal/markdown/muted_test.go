package markdown

import (
	"strings"
	"testing"
)

func TestRenderMutedQuietsTextAndBrightensBold(t *testing.T) {
	blocks, err := RenderMuted("hello **@ada** and `code`", 40)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("%v, %v", blocks, err)
	}
	line := blocks[0].(Text).Lines[0]
	for _, want := range []string{"38;5;" + mutedText + "mhello", "97;1m@ada", "48;5;" + codeBg + "mcode"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q lacks %q", line, want)
		}
	}
	plain, _ := Render("hello", 40)
	if strings.Contains(plain[0].(Text).Lines[0], mutedText) {
		t.Error("Render is muted too")
	}
}
