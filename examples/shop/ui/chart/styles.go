// Package chart is a bar, line or area chart. The server draws the chart as
// SVG and renders the data as a table for a screen reader. The ChartCanvas
// island adds the tooltip, the highlight and keyboard focus.
package chart

import "strconv"

// Kind is the drawing of a chart.
type Kind string

// The kinds of chart.Chart.
const (
	Bar  Kind = "bar"
	Line Kind = "line"
	Area Kind = "area"
)

// Series is one row of numbers with a name.
type Series struct {
	// Name is the name of the series in the legend.
	Name string `json:"name"`
	// Values holds one value for each category.
	Values []float64 `json:"values"`
}

// ChartCanvasProps are the props of the island that adds the tooltip, the
// highlight and keyboard focus to the SVG of the server.
type ChartCanvasProps struct {
	// Categories are the labels of the horizontal axis.
	Categories []string `json:"categories"`
	// Series are the rows of numbers that the tooltip shows.
	Series []Series `json:"series"`
	// TooltipClass holds the classes of the tooltip. It is a Go constant, so
	// the stylesheet build sees it.
	TooltipClass string `json:"tooltipClass"`
}

// rootClass has no gap: the table box is the last flex item and has no
// height, so a gap after the legend would add space.
const rootClass = "flex w-full max-w-lg flex-col text-foreground"

const captionClass = "mb-2 text-sm font-medium"

// boxClass is the box of the drawing. The SVG sets its height from the
// viewBox, with or without the island.
const boxClass = "relative"

// svgClass takes the focus ring: the island gives the SVG a tabindex.
const svgClass = "block h-auto w-full rounded-md outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"

const gridClass = "stroke-border"

const axisClass = "fill-muted-foreground text-[11px]"

// bandClass paints the highlight of the active category. The island sets
// data-active.
const bandClass = "fill-transparent data-active:fill-muted data-active:opacity-60"

// overlayClass is the layer of the island over the drawing. It takes no
// space and no pointer events.
const overlayClass = "pointer-events-none absolute inset-0"

const tooltipClass = "pointer-events-none absolute top-2 z-10 -translate-x-1/2 rounded-md border border-border bg-popover px-2 py-1.5 text-xs whitespace-nowrap text-popover-foreground shadow-md"

const legendClass = "mt-2 flex flex-wrap items-center justify-center gap-4 text-xs text-muted-foreground"

const legendItemClass = "flex items-center gap-1.5"

const swatchClass = "inline-block size-2.5 rounded-xs"

// tableBoxClass holds the data table, which is for a screen reader. A wide
// table stays in this box and never widens the page.
const tableBoxClass = "relative min-w-0 overflow-x-auto"

// tableClass takes the table out of view from the start. The fixed layout
// keeps the table at the 1px width of sr-only, so the box has nothing to
// scroll and is not a scroll region without keyboard access.
const tableClass = "sr-only table-fixed"

const cellClass = "border border-border px-2 py-1 text-left font-normal"

// kind returns the drawing; a zero value is Bar.
func (p ChartProps) kind() Kind {
	switch p.Kind {
	case Line, Area:
		return p.Kind
	}
	return Bar
}

// formatValue writes one number of the table with no trailing zeros.
func formatValue(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
