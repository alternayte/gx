package chart

import (
	"math"
	"strconv"
	"strings"
)

// The size of the drawing in its own units. The SVG scales to the width of
// its box, so the box keeps the aspect ratio of the viewBox before and after
// the island mounts.
const (
	width     = 480
	height    = 240
	padTop    = 12
	padRight  = 12
	padBottom = 28
	padLeft   = 44
	plotW     = width - padLeft - padRight
	plotH     = height - padTop - padBottom
)

const viewBox = "0 0 480 240"

// drawing is the SVG of one chart: the parts in the order they paint. Each
// number is the text of an attribute.
type drawing struct {
	// Left and Right are the ends of a grid line, TickX is the right end of
	// a tick value, LabelY is the baseline of a category name, and Top and
	// Height are the plot rows that a band covers.
	Left, Right, TickX, LabelY, Top, Height string

	Ticks  []tick
	Labels []label
	Bands  []band
	Series []seriesDrawing
}

// tick is one grid line and its value on the vertical axis.
type tick struct {
	Y    string
	Text string
}

// label is the name of one category under the plot.
type label struct {
	X    string
	Text string
}

// band is the column of one category. The island marks the active band
// with data-active, and the band then paints the highlight.
type band struct {
	Index string
	X     string
	Width string
}

// seriesDrawing is the marks of one series: bars, or a line with dots and
// an optional area.
type seriesDrawing struct {
	Bars   []bar
	Area   string
	Line   string
	Dots   []dot
	Fill   string
	Stroke string
	Dot    string
	Fade   string
}

// bar is the rect of one value.
type bar struct {
	Index  string
	X      string
	Y      string
	Width  string
	Height string
}

// dot is the point of one value on a line.
type dot struct {
	Index string
	X     string
	Y     string
}

// The colours of the series are the theme tokens --chart-1 to --chart-5.
// Each class is a whole literal, so the stylesheet build sees it.
var (
	seriesFill   = [5]string{"fill-chart-1", "fill-chart-2", "fill-chart-3", "fill-chart-4", "fill-chart-5"}
	seriesStroke = [5]string{"fill-none stroke-chart-1", "fill-none stroke-chart-2", "fill-none stroke-chart-3", "fill-none stroke-chart-4", "fill-none stroke-chart-5"}
	seriesArea   = [5]string{"fill-chart-1 opacity-25", "fill-chart-2 opacity-25", "fill-chart-3 opacity-25", "fill-chart-4 opacity-25", "fill-chart-5 opacity-25"}
	seriesDot    = [5]string{"fill-chart-1 data-active:[r:4px]", "fill-chart-2 data-active:[r:4px]", "fill-chart-3 data-active:[r:4px]", "fill-chart-4 data-active:[r:4px]", "fill-chart-5 data-active:[r:4px]"}
	seriesSwatch = [5]string{"bg-chart-1", "bg-chart-2", "bg-chart-3", "bg-chart-4", "bg-chart-5"}
)

// niceMax returns a round number at or above the largest value, and the
// step of four ticks below it.
func niceMax(largest float64) (top, step float64) {
	if !(largest > 0) || math.IsInf(largest, 1) {
		return 1, 0.25
	}
	rough := largest / 4
	power := math.Pow(10, math.Floor(math.Log10(rough)))
	step = 10 * power
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*power >= rough {
			step = m * power
			break
		}
	}
	return step * 4, step
}

// positive returns v, or 0 for a negative value, NaN or an infinity: the
// drawing starts at zero.
func positive(v float64) float64 {
	if !(v > 0) || math.IsInf(v, 1) {
		return 0
	}
	return v
}

// num writes a coordinate with at most two decimals.
func num(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

// tickText writes the value of a tick with no float noise, for example 0.3
// and not 0.30000000000000004.
func tickText(v float64) string {
	short, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 12, 64), 64)
	return strconv.FormatFloat(short, 'f', -1, 64)
}

// draw lays out the SVG of the chart. A series draws one value for each
// category; a value with no category has no column and is not drawn.
func (p ChartProps) draw() drawing {
	d := drawing{
		Left:   num(padLeft),
		Right:  num(width - padRight),
		TickX:  num(padLeft - 6),
		LabelY: num(height - 8),
		Top:    num(padTop),
		Height: num(plotH),
	}
	largest := 0.0
	for _, s := range p.Series {
		for _, v := range s.Values {
			largest = math.Max(largest, positive(v))
		}
	}
	top, step := niceMax(largest)
	y := func(v float64) float64 { return padTop + plotH - (v/top)*plotH }
	count := len(p.Categories)
	bandW := float64(plotW)
	if count > 0 {
		bandW = plotW / float64(count)
	}
	center := func(i int) float64 { return padLeft + bandW*(float64(i)+0.5) }

	for i := 0; i <= 4; i++ {
		v := step * float64(i)
		d.Ticks = append(d.Ticks, tick{Y: num(y(v)), Text: tickText(v)})
	}
	for i, c := range p.Categories {
		d.Labels = append(d.Labels, label{X: num(center(i)), Text: c})
		d.Bands = append(d.Bands, band{Index: strconv.Itoa(i), X: num(padLeft + bandW*float64(i)), Width: num(bandW)})
	}

	kind := p.kind()
	for si, s := range p.Series {
		c := si % len(seriesFill)
		sd := seriesDrawing{Fill: seriesFill[c], Stroke: seriesStroke[c], Dot: seriesDot[c], Fade: seriesArea[c]}
		values := s.Values
		if len(values) > count {
			values = values[:count]
		}
		if kind == Bar {
			inner := bandW * 0.7
			w := inner / float64(len(p.Series))
			for i, v := range values {
				x := padLeft + bandW*float64(i) + (bandW-inner)/2 + w*float64(si)
				top := y(positive(v))
				sd.Bars = append(sd.Bars, bar{
					Index:  strconv.Itoa(i),
					X:      num(x + 1),
					Y:      num(top),
					Width:  num(math.Max(w-2, 1)),
					Height: num(math.Max(padTop+plotH-top, 0)),
				})
			}
			d.Series = append(d.Series, sd)
			continue
		}
		points := make([]string, len(values))
		for i, v := range values {
			points[i] = num(center(i)) + "," + num(y(positive(v)))
			sd.Dots = append(sd.Dots, dot{Index: strconv.Itoa(i), X: num(center(i)), Y: num(y(positive(v)))})
		}
		sd.Line = strings.Join(points, " ")
		if kind == Area && len(points) > 0 {
			base := num(y(0))
			sd.Area = num(center(0)) + "," + base + " " + sd.Line + " " + num(center(len(points)-1)) + "," + base
		}
		d.Series = append(d.Series, sd)
	}
	return d
}

// label returns the accessible name of the drawing: the title, the names
// of the series and the number of points.
func (p ChartProps) label() string {
	names := make([]string, len(p.Series))
	for i, s := range p.Series {
		names[i] = s.Name
	}
	return p.Title + ". " + strings.Join(names, ", ") + ". " + strconv.Itoa(len(p.Categories)) + " points."
}

// swatch returns the colour class of the legend mark of series i.
func swatch(i int) string { return seriesSwatch[i%len(seriesSwatch)] }
