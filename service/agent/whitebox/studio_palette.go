package whitebox

import (
	"fmt"
	"math"
)

// Additional swatches split one engineering material into finish roles in
// studio lighting only. They must never be written to a material ID channel.
const (
	tableWood uint16 = flutedOak + 1 + iota
	bedWood
	frameWood
	studioColorCount
)

var studioRoleNames = [studioColorCount]string{
	ivory: "wall", floorOak: "floor", oak: "panel", tableWood: "table",
	bedWood: "bed", frameWood: "frame", flutedOak: "fluted", stone: "stone",
	quartz: "quartz", ceramic: "ceramic", champagne: "metal", linen: "textile",
	blueLinen: "accent", charcoal: "charcoal",
}

// The sRGB color schedule is shared by design records and the renderer.
// These are art-directed base tints, not measured samples or display targets.
var studioSchemes = map[string][studioColorCount]uint32{
	"oak_mist": {
		ivory: 0xF1EDE6, floorOak: 0xD5C5AD, oak: 0xD0B796, tableWood: 0xC19D75,
		bedWood: 0xB79671, frameWood: 0x9C7753, flutedOak: 0xA67D59, stone: 0xD6CBBA,
		quartz: 0xEBE6DA, ceramic: 0xF6F5F1, champagne: 0x977958, linen: 0xDCD2C1,
		blueLinen: 0x809DAF, charcoal: 0x393D42,
	},
	"walnut_sage": {
		ivory: 0xEEEAE1, floorOak: 0xBBA893, oak: 0x98725C, tableWood: 0x775442,
		bedWood: 0x886853, frameWood: 0x614638, flutedOak: 0x6D5040, stone: 0xC8C2B7,
		quartz: 0xE3E0D9, ceramic: 0xF5F4EF, champagne: 0x8E7B63, linen: 0xD4CCB9,
		blueLinen: 0x889C88, charcoal: 0x343A39,
	},
}

// StudioPaletteValid also accepts the empty name, which preserves prior renders.
func StudioPaletteValid(name string) bool {
	_, ok := studioSchemes[name]
	return name == "" || ok
}

// StudioPaletteColors returns a new logical role to sRGB color map for each
// named scheme. A missing override or unknown scheme returns nil.
func StudioPaletteColors(name string) map[string]string {
	scheme, ok := studioSchemes[name]
	if !ok {
		return nil
	}
	colors := make(map[string]string)
	for code, role := range studioRoleNames {
		if role != "" {
			colors[role] = fmt.Sprintf("#%06X", scheme[code])
		}
	}
	return colors
}

func studioColorRole(code uint16, kind string) uint16 {
	if code == oak {
		switch kind {
		case "desk", "table":
			return tableWood
		case "bed":
			return bedWood
		case "chair", "bench", "sofa":
			return frameWood
		}
	}
	return code
}

// Decode once per scene, never once per ray. Neutral and glass remain
// physically distinct from any interior palette.
func studioColors(name string) [studioColorCount]Vec {
	var colors [studioColorCount]Vec
	copy(colors[:], studioSwatches[:])
	colors[tableWood], colors[bedWood], colors[frameWood] = colors[oak], colors[oak], colors[oak]
	if scheme, ok := studioSchemes[name]; ok {
		for i, role := range studioRoleNames {
			if role == "" {
				continue
			}
			for channel := range 3 {
				v := float64(byte(scheme[i]>>((2-channel)*8))) / 255
				if v <= .04045 {
					v /= 12.92
				} else {
					v = math.Pow((v+.055)/1.055, 2.4)
				}
				colors[i][channel] = v
			}
		}
	}
	return colors
}
