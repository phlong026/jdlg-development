package agent

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	planDimensionLineTolerance = 0.45
	planDimensionEdgeLimit     = 20.0
	planDimensionTotalMinGap   = 1.5
	planDimensionTotalMaxGap   = 4.5
	planDimensionMinCoverage   = 20.0
	planDimensionCenterSlop    = 8.0
	planDimensionConflictSlop  = 2.0
)

type planDimensionNumber struct {
	grouped bool
	value   int
	x       float64
	y       float64
}

type planDimensionAxis struct {
	line func(planDimensionNumber) float64
	pos  func(planDimensionNumber) float64
}

// checkPlanDimensions verifies only unambiguous outer dimension chains from a
// PDF text layer. A chain is counted when its segment labels are geometrically
// complete and exactly one nearby outer total label can be identified.
func checkPlanDimensions(spans []readDocumentTextSpan) (checked int, conflict bool) {
	numbers := planDimensionNumbers(spans)
	if len(numbers) < 4 {
		return 0, false
	}

	axes := [...]planDimensionAxis{
		{line: func(n planDimensionNumber) float64 { return n.y }, pos: func(n planDimensionNumber) float64 { return n.x }},
		{line: func(n planDimensionNumber) float64 { return n.x }, pos: func(n planDimensionNumber) float64 { return n.y }},
	}
	for _, axis := range axes {
		for _, line := range planDimensionLines(numbers, axis) {
			total, ok := planDimensionChainTotal(line, numbers, axis)
			if !ok {
				continue
			}
			checked++
			sum := 0
			for _, number := range line.numbers {
				sum += number.value
			}
			if sum != total {
				conflict = true
			}
		}
	}
	return checked, conflict
}

func planDimensionNumbers(spans []readDocumentTextSpan) []planDimensionNumber {
	numbers := make([]planDimensionNumber, 0, len(spans))
	for _, span := range spans {
		if math.IsNaN(span.CX) || math.IsInf(span.CX, 0) || span.CX < 0 || span.CX > 100 ||
			math.IsNaN(span.CY) || math.IsInf(span.CY, 0) || span.CY < 0 || span.CY > 100 {
			continue
		}
		// Adjacent labels from txtwrite can share a single bounding box.
		// Keep that one observed position and add its complete digit groups.
		// A merged label may contribute segments but can never act as a total.
		parts := strings.Fields(span.Text)
		if len(parts) == 0 || len(parts) > 3 {
			continue
		}
		sum := 0
		for _, text := range parts {
			n, err := strconv.Atoi(text)
			if err != nil || len(text) > 6 || n < 50 || n > 100000 || text[0] < '0' || text[0] > '9' {
				sum = 0
				break
			}
			sum += n
		}
		if sum > 0 && sum <= 100000 {
			numbers = append(numbers, planDimensionNumber{value: sum, x: span.CX, y: span.CY, grouped: len(parts) > 1})
		}
	}
	return numbers
}

type planDimensionLine struct {
	coordinate float64
	numbers    []planDimensionNumber
}

func planDimensionLines(numbers []planDimensionNumber, axis planDimensionAxis) []planDimensionLine {
	sorted := append([]planDimensionNumber(nil), numbers...)
	sort.Slice(sorted, func(i, j int) bool { return axis.line(sorted[i]) < axis.line(sorted[j]) })
	lines := make([]planDimensionLine, 0, 4)
	for _, number := range sorted {
		coordinate := axis.line(number)
		if len(lines) == 0 || math.Abs(coordinate-lines[len(lines)-1].coordinate) > planDimensionLineTolerance {
			lines = append(lines, planDimensionLine{coordinate: coordinate, numbers: []planDimensionNumber{number}})
			continue
		}
		line := &lines[len(lines)-1]
		count := float64(len(line.numbers))
		line.coordinate = (line.coordinate*count + coordinate) / (count + 1)
		line.numbers = append(line.numbers, number)
	}

	outer := lines[:0]
	for _, line := range lines {
		if len(line.numbers) >= 3 && (line.coordinate <= planDimensionEdgeLimit || line.coordinate >= 100-planDimensionEdgeLimit) {
			outer = append(outer, line)
		}
	}
	return outer
}

func planDimensionChainTotal(line planDimensionLine, all []planDimensionNumber, axis planDimensionAxis) (int, bool) {
	numbers := append([]planDimensionNumber(nil), line.numbers...)
	sort.Slice(numbers, func(i, j int) bool { return axis.pos(numbers[i]) < axis.pos(numbers[j]) })

	scales := make([]float64, 0, len(numbers)-1)
	for i := 1; i < len(numbers); i++ {
		delta := axis.pos(numbers[i]) - axis.pos(numbers[i-1])
		if delta <= 0.05 {
			return 0, false
		}
		scales = append(scales, 2*delta/float64(numbers[i].value+numbers[i-1].value))
	}
	sort.Float64s(scales)
	if scales[0]/scales[len(scales)-1] < 0.65 {
		return 0, false
	}
	medianScale := scales[len(scales)/2]
	if len(scales)%2 == 0 {
		medianScale = (scales[len(scales)/2-1] + medianScale) / 2
	}
	start := axis.pos(numbers[0]) - float64(numbers[0].value)*medianScale/2
	end := axis.pos(numbers[len(numbers)-1]) + float64(numbers[len(numbers)-1].value)*medianScale/2
	coverage := end - start
	if coverage < planDimensionMinCoverage || start < -1 || end > 101 {
		return 0, false
	}
	center := (start + end) / 2

	maxSegment := 0
	for _, number := range numbers {
		if number.value > maxSegment {
			maxSegment = number.value
		}
	}
	candidates := make([]int, 0, 1)
	candidateCenterDelta := 0.0
	for _, number := range all {
		gap := axis.line(number) - line.coordinate
		if line.coordinate <= planDimensionEdgeLimit {
			gap = -gap
		}
		if number.grouped || gap < planDimensionTotalMinGap || gap > planDimensionTotalMaxGap ||
			math.Abs(axis.pos(number)-center) > planDimensionCenterSlop || number.value <= maxSegment {
			continue
		}
		candidates = append(candidates, number.value)
		candidateCenterDelta = math.Abs(axis.pos(number) - center)
	}
	if len(candidates) != 1 {
		return 0, false
	}
	segmentSum := 0
	for _, number := range numbers {
		segmentSum += number.value
	}
	// A displaced total is common for rotated vertical labels. It is safe to
	// accept when the arithmetic closes, but not safe to call a mismatch when
	// the displacement could instead mean an omitted edge label.
	if segmentSum != candidates[0] && candidateCenterDelta > planDimensionConflictSlop {
		return 0, false
	}
	return candidates[0], true
}
