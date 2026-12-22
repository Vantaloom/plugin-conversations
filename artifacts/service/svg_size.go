package service

import (
	"bytes"
	"encoding/xml"
	"math"
	"strconv"
	"strings"
)

// svgSize reads an SVG's intrinsic size from its root element: width / height in px (or unitless), else the viewBox's
// width / height. The conversations ledger sniffs raster formats itself; SVG it cannot, and the flow's big card needs
// the aspect ratio before the picture loads (its row height is computed before it is mounted).
func svgSize(data []byte) (uint32, uint32, bool) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err != nil {
			return 0, 0, false
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if !strings.EqualFold(start.Name.Local, "svg") {
			return 0, 0, false
		}
		var width, height, viewBox string
		for _, a := range start.Attr {
			switch strings.ToLower(a.Name.Local) {
			case "width":
				width = a.Value
			case "height":
				height = a.Value
			case "viewbox":
				viewBox = a.Value
			}
		}
		w, wok := svgLength(width)
		h, hok := svgLength(height)
		if wok && hok {
			return w, h, true
		}
		fields := strings.FieldsFunc(viewBox, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' })
		if len(fields) == 4 {
			vw, err1 := strconv.ParseFloat(fields[2], 64)
			vh, err2 := strconv.ParseFloat(fields[3], 64)
			if err1 == nil && err2 == nil && vw > 0 && vh > 0 {
				return roundPx(vw), roundPx(vh), true
			}
		}
		return 0, 0, false
	}
}

// svgLength: "300", "300px", "300.5" → px; percentages and other units are not an intrinsic size.
func svgLength(raw string) (uint32, bool) {
	v := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "px"))
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		return 0, false
	}
	return roundPx(f), true
}

func roundPx(f float64) uint32 {
	return uint32(max(1, math.Round(min(f, 1<<20))))
}
