package dashboardtemplate

// normalizeHeights maps values to 5–100 for bar/spark display.
func normalizeHeights(vals []float64) []int {
	if len(vals) == 0 {
		return nil
	}
	min, max := vals[0], vals[0]
	for _, v := range vals {
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	span := max - min
	out := make([]int, len(vals))
	for i, v := range vals {
		var pct float64
		if span <= 0 {
			pct = 0.5
		} else {
			pct = (v - min) / span
		}
		h := int(5 + pct*95)
		if h < 5 {
			h = 5
		}
		if h > 100 {
			h = 100
		}
		out[i] = h
	}
	return out
}
