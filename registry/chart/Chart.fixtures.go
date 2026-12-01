package chart

import "github.com/alternayte/gx"

var months = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun"}

var visitors = []Series{
	{Name: "Desktop", Values: []float64{186, 305, 237, 73, 209, 214}},
	{Name: "Mobile", Values: []float64{80, 200, 120, 190, 130, 140}},
}

var desktop = []Series{
	{Name: "Desktop", Values: []float64{186, 305, 237, 73, 209, 214}},
}

// year has twelve categories: the data table is wider than a narrow screen.
var year = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

var revenue = []Series{
	{Name: "Revenue", Values: []float64{1250, 1480, 1320, 1710, 1650, 1890, 2040, 1980, 2210, 2350, 2190, 2620}},
}

var ChartFixtures = gx.Fixtures[ChartProps]{
	"Bar":  {Id: "chart-bar", Title: "Visitors", Categories: months, Series: visitors},
	"Line": {Id: "chart-line", Title: "Visitors", Kind: Line, Categories: months, Series: visitors},
	"Area": {Id: "chart-area", Title: "Visitors", Kind: Area, Categories: months, Series: desktop},
	"Year": {Id: "chart-year", Title: "Revenue", Categories: year, Series: revenue},
}
