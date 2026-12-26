// 產生所有圖示：在 icons 資料夾執行 go run main.go
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

type rgb [3]float64

// draw 畫盾牌加電源符號；bg = 整張底色（Android 圖示），否則背景透明
func draw(n int, shield rgb, bg *rgb, scale float64) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	const ss = 4
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			var r, g, b, a float64
			for i := 0; i < ss*ss; i++ {
				u := ((float64(x)+(float64(i%ss)+.5)/ss)/float64(n)*2 - 1) / scale
				v := ((float64(y)+(float64(i/ss)+.5)/ss)/float64(n)*2 - 1) / scale
				c, on := rgb{}, false
				if bg != nil {
					c, on = *bg, true
				}
				if inShield(u, v) {
					c, on = shield, true
				}
				if inPower(u, v+.04) {
					c, on = rgb{255, 255, 255}, true
				}
				if on {
					r, g, b, a = r+c[0], g+c[1], b+c[2], a+1
				}
			}
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a / (ss * ss) * 255)})
			}
		}
	}
	return img
}

func inShield(x, y float64) bool {
	if y < -.86 || y > .96 {
		return false
	}
	w := .8
	if y > 0 {
		w = .8 * math.Sqrt(math.Max(0, 1-math.Pow(y/.96, 2)))
	}
	top := -.66 - .2*(1-math.Pow(math.Min(1, math.Abs(x)/.8), 1.5))
	return math.Abs(x) <= w && y >= top
}

func inPower(x, y float64) bool {
	r, w := math.Hypot(x, y), .075
	if math.Abs(r-.38) <= w && !(y < 0 && math.Abs(x) < .2) {
		return true
	}
	return math.Abs(x) <= w && y > -.5 && y < -.02
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func encode(m image.Image) []byte {
	var b bytes.Buffer
	must(png.Encode(&b, m))
	return b.Bytes()
}

func save(path string, b []byte) {
	must(os.MkdirAll(filepath.Dir(path), 0o755))
	must(os.WriteFile(path, b, 0o644))
}

func ico(c rgb) []byte {
	sizes := []int{16, 20, 24, 32, 48, 64, 256}
	var head, body bytes.Buffer
	_ = binary.Write(&head, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	for _, n := range sizes {
		p := encode(draw(n, c, nil, 1))
		head.Write([]byte{byte(n), byte(n), 0, 0, 1, 0, 32, 0})
		_ = binary.Write(&head, binary.LittleEndian, []uint32{uint32(len(p)), uint32(6 + 16*len(sizes) + body.Len())})
		body.Write(p)
	}
	return append(head.Bytes(), body.Bytes()...)
}

func main() {
	blue, green, gray, navy := rgb{37, 99, 235}, rgb{15, 157, 107}, rgb{118, 128, 148}, rgb{20, 34, 66}
	save("../pc/icon.ico", ico(blue))
	save("../pc/on.ico", ico(green))
	save("../pc/off.ico", ico(gray))
	res := "../android/app/src/main/res/"
	for d, k := range map[string]float64{"mdpi": 1, "hdpi": 1.5, "xhdpi": 2, "xxhdpi": 3, "xxxhdpi": 4} {
		save(res+"mipmap-"+d+"/ic_launcher.png", encode(draw(int(48*k), blue, &navy, .72)))
		save(res+"mipmap-"+d+"/ic_launcher_foreground.png", encode(draw(int(108*k), blue, nil, .46)))
	}
}
