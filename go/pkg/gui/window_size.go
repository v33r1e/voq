package gui

const (
	minWindowWidth      = 640
	minWindowHeight     = 480
	defaultWindowWidth  = 1200
	defaultWindowHeight = 800
)

// clampWindowSize constrains a target desktop window size to fit within the
// primary display's usable work area (in logical pixels / points) while
// preserving a usable minimum floor.
func clampWindowSize(targetW, targetH, workW, workH int) (int, int) {
	w, h := targetW, targetH
	if w <= 0 {
		w = defaultWindowWidth
	}
	if h <= 0 {
		h = defaultWindowHeight
	}
	if workW <= 0 || workH <= 0 {
		return w, h
	}

	const marginW = 16
	const marginH = 36

	availW := workW
	if workW > minWindowWidth+marginW {
		availW = workW - marginW
	} else if workW > minWindowWidth {
		availW = minWindowWidth
	}

	availH := workH
	if workH > minWindowHeight+marginH {
		availH = workH - marginH
	} else if workH > minWindowHeight {
		availH = minWindowHeight
	}

	if w > availW {
		w = availW
	}
	if h > availH {
		h = availH
	}

	if w < 320 {
		w = 320
	}
	if h < 240 {
		h = 240
	}
	return w, h
}

// computeInitialWindowSize queries the active platform's primary display work
// area and clamps the desired initial window dimensions to fit on screen.
func computeInitialWindowSize(targetW, targetH int) (int, int) {
	workW, workH := primaryDisplayWorkArea()
	return clampWindowSize(targetW, targetH, workW, workH)
}
