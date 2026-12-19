package winresource

// Coordinates mirror the original mark in internal/app/web/mark.svg. Plain
// DIBs keep the icon independent of platform graphics or compression codecs.
type line struct{ x, y, dx, dy float64 }

var inbox = []line{
	{8, 19, 0, 9}, {8, 28, 2, 2}, {10, 30, 20, 0}, {30, 30, 2, -2}, {32, 28, 0, -9},
	{8, 22, 7, 0}, {15, 22, 2, 3}, {17, 25, 6, 0}, {23, 25, 2, -3}, {25, 22, 7, 0},
}
var arrow = []line{{20, 8, 0, 11}, {15, 14, 5, 5}, {20, 19, 5, -5}}

func onStroke(lines []line, x, y, r float64) bool {
	for _, l := range lines {
		a, b := x-l.x, y-l.y
		t := max(0.0, min(1.0, (a*l.dx+b*l.dy)/(l.dx*l.dx+l.dy*l.dy)))
		dx, dy := a-t*l.dx, b-t*l.dy
		if dx*dx+dy*dy <= r*r {
			return true
		}
	}
	return false
}

// NotificationIcon returns the same mark in the current tray status color.
// The caller supplies RGB without an alpha channel.
func NotificationIcon(rgb uint32) []byte { return renderIcon(32, rgb) }

func icon(n int) []byte { return renderIcon(n, 0x086651) }
func renderIcon(n int, rgb uint32) []byte {
	// The DIB includes the bottom-up BGRA XOR image and a 1-bit AND mask.
	stride := (n + 31) / 32 * 4
	data := make([]byte, 40+4*n*n+stride*n)
	le.PutUint32(data, 40)
	le.PutUint32(data[4:], uint32(n))
	le.PutUint32(data[8:], uint32(2*n))
	le.PutUint16(data[12:], 1)
	le.PutUint16(data[14:], 32)
	mask := data[40+4*n*n:]
	const samples = 4
	for j := 0; j < n; j++ {
		for i := 0; i < n; i++ {
			var red, green, blue, count int
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					x := (float64(i*samples+sx) + 0.5) * 40 / float64(n*samples)
					y := (float64(j*samples+sy) + 0.5) * 40 / float64(n*samples)
					dx, dy := x-max(11.0, min(29.0, x)), y-max(11.0, min(29.0, y))
					if dx*dx+dy*dy > 121 {
						continue
					}
					r, g, b := int(rgb>>16)&255, int(rgb>>8)&255, int(rgb)&255
					if y < 21 && onStroke(arrow, x, y, 1.3) {
						r, g, b = 189, 237, 148
					} else if y > 17 && onStroke(inbox, x, y, 1.2) {
						r, g, b = 255, 255, 255
					}
					red += r
					green += g
					blue += b
					count++
				}
			}
			row := n - 1 - j
			if count == 0 {
				mask[row*stride+i/8] |= 1 << (7 - i%8)
				continue
			}
			p := 40 + (row*n+i)*4
			data[p], data[p+1], data[p+2], data[p+3] = byte(blue/count), byte(green/count), byte(red/count), byte((count*255+8)/16)
		}
	}
	return data
}
