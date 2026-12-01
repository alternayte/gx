package chart

import (
	"regexp"
	"strings"
	"testing"

	"github.com/alternayte/gx"
)

// TestREQ_REG_09_ChartServerDrawn checks issue 42: the server draws the SVG
// with a bar for each value, so the page shows the chart with no script and
// the box does not change at mount, and the data table is sr-only with a
// fixed layout in a box with overflow, so a wide table never widens the
// page and the box has nothing to scroll.
func TestREQ_REG_09_ChartServerDrawn(t *testing.T) {
	var b strings.Builder
	if err := gx.RenderNode(&b, Chart(ChartFixtures["Bar"])); err != nil {
		t.Fatal(err)
	}
	html := b.String()

	svg := regexp.MustCompile(`<svg [^>]*>`).FindString(html)
	for _, want := range []string{`role="img"`, `aria-label="Visitors. Desktop, Mobile. 6 points."`, `viewBox="0 0 480 240"`, `data-chart-svg`} {
		if !strings.Contains(svg, want) {
			t.Errorf("the svg element %q lacks %s", svg, want)
		}
	}
	// Two series of six values: twelve bars, and one band for each category.
	if n := len(regexp.MustCompile(`<rect [^>]*data-chart-point=`).FindAllString(html, -1)); n != 12 {
		t.Errorf("the svg has %d bars, want 12:\n%s", n, html)
	}
	if n := len(regexp.MustCompile(`<rect [^>]*data-chart-band=`).FindAllString(html, -1)); n != 6 {
		t.Errorf("the svg has %d bands, want 6", n)
	}
	// The largest value is 305, so the top tick is 400.
	if !regexp.MustCompile(`>\s*400\s*</text>`).MatchString(html) {
		t.Errorf("the vertical axis lacks the tick 400")
	}
	if !regexp.MustCompile(`<div class="[^"]*\bmin-w-0\b[^"]*\boverflow-x-auto\b[^"]*">\s*<table class="sr-only\b`).MatchString(html) {
		t.Errorf("the table is not sr-only in a box with min-w-0 and overflow-x-auto:\n%s", html)
	}
	if !strings.Contains(html, `<table class="sr-only table-fixed">`) {
		t.Errorf("the table lacks table-fixed: sr-only alone leaves a wide table at its content width")
	}
}
