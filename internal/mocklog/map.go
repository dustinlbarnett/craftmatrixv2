package mocklog

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"time"

	"craftmatrix/internal/worldmap"
)

// MapWorlds is what a server with the live map has drawn. Nobody was in the End.
func MapWorlds() []map[string]any {
	return []map[string]any{
		{"id": "overworld", "dimension": "minecraft:overworld"},
		{"id": "the_nether", "dimension": "minecraft:the_nether"},
		{"id": "the_end", "dimension": "minecraft:the_end"},
	}
}

// MapPlayers returns players that walk in circles.
func MapPlayers() []map[string]any {
	player := func(name, id, world string, x, z, radius, seconds float64) map[string]any {
		a := float64(time.Now().UnixMilli()) / 1000 / seconds * 2 * math.Pi
		tenth := func(v float64) float64 { return math.Round(v*10) / 10 }
		return map[string]any{"name": name, "uuid": "00000000-0000-4000-8000-00000000000" + id, "map": world,
			"x": tenth(x + radius*math.Cos(a)), "y": 72.0, "z": tenth(z + radius*math.Sin(a)), "yaw": tenth(math.Mod(a*180/math.Pi, 360))}
	}
	return []map[string]any{
		player("Alex", "1", "overworld", 90, -40, 60, 90),
		player("Steve", "2", "overworld", -420, 260, 40, 70),
		player("Notch", "3", "the_nether", 20, 10, 25, 60),
	}
}

// MapTile draws a picture like those of BlueMap. It returns nil where nothing
// is drawn.
func MapTile(world string, level, x, z int) []byte {
	paint := map[string]func(x, z float64) (color.RGBA, float64){"overworld": overworld, "the_nether": nether}[world]
	if paint == nil || level < 1 || level > worldmap.Levels {
		return nil
	}
	scale := 1
	for range level - 1 {
		scale *= worldmap.LevelFactor
	}
	const size = worldmap.TileSize + 1
	img, drawn := image.NewNRGBA(image.Rect(0, 0, size, 2*size)), false
	for row := range size {
		for col := range size {
			bx, bz := float64((x*worldmap.TileSize+col)*scale), float64((z*worldmap.TileSize+row)*scale)
			// Chunks around the spawn were visited.
			if cx, cz := math.Floor(bx/16)*16, math.Floor(bz/16)*16; math.Hypot(cx, cz) > 900+300*noise(cx/200, cz/200, 9) {
				continue
			}
			c, h := paint(bx, bz)
			drawn = true
			img.SetNRGBA(col, row, color.NRGBA(c))
			v := uint16(int16(h))
			img.SetNRGBA(col, size+row, color.NRGBA{0, uint8(v >> 8), uint8(v), 255})
		}
	}
	if !drawn {
		return nil
	}
	var b bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img)
	return b.Bytes()
}

func noise(x, z float64, seed int) float64 {
	at := func(x, z float64) float64 {
		n := uint32(int32(x))*374761393 + uint32(int32(z))*668265263 + uint32(seed)*2246822519
		n = (n ^ n>>13) * 1274126177
		return float64((n^n>>16)&0xffff) / 0xffff
	}
	x0, z0 := math.Floor(x), math.Floor(z)
	smooth := func(t float64) float64 { return t * t * (3 - 2*t) }
	u, v := smooth(x-x0), smooth(z-z0)
	top := at(x0, z0)*(1-u) + at(x0+1, z0)*u
	low := at(x0, z0+1)*(1-u) + at(x0+1, z0+1)*u
	return top*(1-v) + low*v
}

func hills(x, z float64, seed int) float64 {
	return 0.55*noise(x/260, z/260, seed) + 0.27*noise(x/110, z/110, seed+1) + 0.13*noise(x/45, z/45, seed+2) + 0.05*noise(x/12, z/12, seed+3)
}

// Colors by height, from the lowest.
type band struct {
	below float64
	color.RGBA
}

func pick(list []band, h float64) color.RGBA {
	return list[slices.IndexFunc(list, func(b band) bool { return h < b.below })].RGBA
}

func overworld(x, z float64) (color.RGBA, float64) {
	h := 30 + 75*hills(x, z, 1)
	if h < 62 {
		f := (62 - h) / 32
		return color.RGBA{uint8(60 - 25*f), uint8(95 - 40*f), uint8(190 - 60*f), 255}, 62
	}
	trees := noise(x/3, z/3, 20) + 1.2*noise(x/120, z/120, 21)
	if h > 64 && h < 84 && trees > 1.35 {
		return color.RGBA{50, 92, 38, 255}, h + 6
	}
	return pick([]band{{64, color.RGBA{219, 207, 160, 255}}, {80, color.RGBA{112, 158, 72, 255}}, {87, color.RGBA{125, 135, 100, 255}}, {93, color.RGBA{128, 128, 128, 255}}, {999, color.RGBA{240, 246, 248, 255}}}, h), h
}

func nether(x, z float64) (color.RGBA, float64) {
	h := 20 + 60*hills(x, z, 50)
	return pick([]band{{40, color.RGBA{212, 90, 18, 255}}, {52, color.RGBA{98, 38, 38, 255}}, {58, color.RGBA{84, 64, 52, 255}}, {999, color.RGBA{22, 126, 134, 255}}}, h), max(h, 32)
}
