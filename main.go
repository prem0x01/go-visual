// Command go-visual streams the webcam to the terminal as live ASCII art.
//
// It depends on nothing outside the Go standard library: frames are pulled from
// a Video4Linux2 device with raw ioctl/mmap syscalls, the luma plane is mapped
// onto an ASCII ramp, and the result is blitted with ANSI cursor-home escapes
// for flicker-free output. Linux only.
//
// Three modes:
//
//	go-visual                       # local viewer (default)
//	go-visual -serve :9000          # capture + broadcast to TCP viewers
//	go-visual -connect host:9000    # remote viewer (no camera needed)
package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"go-visual/internal/gesture"
	"go-visual/internal/render"
	"go-visual/internal/stream"
	"go-visual/internal/term"
	"go-visual/internal/v4l2"
)

func main() {
	device := flag.String("device", "/dev/video0", "V4L2 capture device")
	width := flag.Int("width", 640, "requested capture width (driver may adjust)")
	height := flag.Int("height", 480, "requested capture height (driver may adjust)")
	fps := flag.Int("fps", 30, "target frames per second")
	ramp := flag.String("ramp", "detailed", "character ramp: detailed | blocks | simple")
	color := flag.Bool("color", true, "24-bit ANSI color output")
	contrast := flag.Bool("contrast", true, "auto-stretch contrast for clarity")
	mirror := flag.Bool("mirror", true, "mirror horizontally (selfie view)")
	gamma := flag.Float64("gamma", 1.2, "gamma: >1 brightens midtones, <1 darkens")
	invert := flag.Bool("invert", false, "flip ramp (for light terminals / negative look)")
	serve := flag.String("serve", "", "broadcast to TCP viewers at this address, e.g. :9000")
	connect := flag.String("connect", "", "view a remote stream at host:port (no camera used)")
	flag.Parse()

	rampStr, ok := render.Ramps[*ramp]
	if !ok {
		fmt.Fprintf(os.Stderr, "go-visual: unknown ramp %q (use detailed|blocks|simple)\n", *ramp)
		os.Exit(2)
	}

	opts := render.Options{
		Ramp:     rampStr,
		Invert:   *invert,
		Color:    *color,
		Contrast: *contrast,
		Mirror:   *mirror,
		Gamma:    *gamma,
	}

	var err error
	switch {
	case *connect != "":
		err = runViewer(*connect)
	case *serve != "":
		err = runServer(*device, *width, *height, *fps, opts, *serve)
	default:
		err = runLocal(*device, *width, *height, *fps, opts)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "go-visual:", err)
		os.Exit(1)
	}
}

// openCamera opens the device and starts streaming at the requested geometry.
func openCamera(device string, width, height int) (*v4l2.Device, error) {
	dev, err := v4l2.Open(device)
	if err != nil {
		return nil, err
	}
	if err := dev.SetFormat(width, height); err != nil {
		dev.Close()
		return nil, err
	}
	if err := dev.Start(); err != nil {
		dev.Close()
		return nil, err
	}
	return dev, nil
}

// runLocal shows the webcam in this terminal (the original behaviour). The
// character size is steered live by raising/lowering a hand in front of the
// camera, with +/- keys as a fallback.
func runLocal(device string, width, height, fps int, opts render.Options) error {
	dev, err := openCamera(device, width, height)
	if err != nil {
		return err
	}
	defer dev.Close()

	ctl, cleanup := enterDisplay()
	defer cleanup()

	renderer := render.New(opts)
	det := gesture.New()
	srcW, srcH, stride := dev.Width(), dev.Height(), dev.BytesPerLine()
	rows, cols := term.Size()
	size := ctl.size.Load()
	// One row is reserved for the HUD; the rest is fit then scaled by size.
	outW, outH := fitScaled(srcW, srcH, rows-1, cols, size)
	budget := time.Second / time.Duration(max(fps, 1))

	for !ctl.stop.Load() {
		start := time.Now()
		if r, c := term.Size(); r != rows || c != cols {
			rows, cols = r, c
			outW, outH = fitScaled(srcW, srcH, rows-1, cols, size)
			fmt.Print(term.ClearScreen)
		}
		err := dev.Capture(func(frame []byte) {
			g := det.Detect(frame, srcW, srcH, stride)
			if g.Present {
				ctl.size.Store(sizeFromHeight(g.Y))
			}
			if ns := ctl.size.Load(); ns != size {
				size = ns
				outW, outH = fitScaled(srcW, srcH, rows-1, cols, size)
				fmt.Print(term.ClearScreen)
			}
			fmt.Print(term.Home + sizeHUD("go-visual", size, g.Present) +
				renderer.Render(render.Frame{Data: frame, Width: srcW, Height: srcH, BytesPerLine: stride}, outW, outH))
		})
		if err != nil {
			if ctl.stop.Load() {
				break
			}
			return err
		}
		if rem := budget - time.Since(start); rem > 0 {
			time.Sleep(rem)
		}
	}
	return nil
}

// maxCharSize is the chunkiest the live control allows: each glyph then covers
// maxCharSize× the area of the finest (size 1) rendering.
const maxCharSize = 6

// fitScaled fits the source to a rows×cols terminal, then shrinks the grid by
// an integer character-size factor: size 1 is full detail, size 2 halves the
// cell count so each glyph covers twice the area (a "bigger character"), and so
// on. Result stays ≥1×1.
func fitScaled(srcW, srcH, rows, cols int, size int64) (outW, outH int) {
	if size < 1 {
		size = 1
	}
	fitW, fitH := render.Fit(srcW, srcH, rows, cols)
	return max(fitW/int(size), 1), max(fitH/int(size), 1)
}

// sizeFromHeight maps a hand's normalized vertical position (0 top .. 1 bottom)
// to a character size: a raised hand (near the top) yields big characters, a
// lowered hand yields the finest. A central dead band is mapped through a
// usable range so the extremes are reachable without touching the frame edges.
func sizeFromHeight(y float64) int64 {
	const top, bottom = 0.20, 0.80 // the part of the frame that spans the range
	t := (bottom - y) / (bottom - top)
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return 1 + int64(t*float64(maxCharSize-1)+0.5)
}

// sizeHUD renders the one-line status shown above the image.
func sizeHUD(label string, size int64, gesture bool) string {
	src := "+/- keys"
	if gesture {
		src = "✋ hand"
	}
	return fmt.Sprintf("\033[1;36m%s\033[0m  char size: %dx  (%s · raise/lower hand · q to quit)\033[K\n",
		label, size, src)
}

// runServer captures the webcam, shows a local preview, and broadcasts frames to
// any number of TCP viewers — each rendered to its own terminal size.
func runServer(device string, width, height, fps int, opts render.Options, addr string) error {
	dev, err := openCamera(device, width, height)
	if err != nil {
		return err
	}
	defer dev.Close()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	defer ln.Close()

	hub := stream.NewHub()
	defer hub.Close()

	// Viewers see the un-mirrored image (mirror is only natural for self-view).
	streamOpts := opts
	streamOpts.Mirror = false
	factory := func(h stream.Handshake) stream.RenderFunc {
		r := render.New(streamOpts)
		cols, rows := int(h.Cols), int(h.Rows)
		return func(frame []byte, srcW, srcH, stride int) []byte {
			outW, outH := render.Fit(srcW, srcH, rows, cols)
			return []byte(r.Render(render.Frame{Data: frame, Width: srcW, Height: srcH, BytesPerLine: stride}, outW, outH))
		}
	}
	go stream.Serve(ln, hub, factory)

	ctl, cleanup := enterDisplay()
	defer cleanup()

	local := render.New(opts) // mirrored self-view
	det := gesture.New()
	srcW, srcH, stride := dev.Width(), dev.Height(), dev.BytesPerLine()
	rows, cols := term.Size()
	size := ctl.size.Load()
	outW, outH := fitScaled(srcW, srcH, rows-1, cols, size) // leave a row for the HUD
	budget := time.Second / time.Duration(max(fps, 1))

	for !ctl.stop.Load() {
		start := time.Now()
		if r, c := term.Size(); r != rows || c != cols {
			rows, cols = r, c
			outW, outH = fitScaled(srcW, srcH, rows-1, cols, size)
			fmt.Print(term.ClearScreen)
		}
		err := dev.Capture(func(frame []byte) {
			hub.Publish(frame, srcW, srcH, stride)
			g := det.Detect(frame, srcW, srcH, stride)
			if g.Present {
				ctl.size.Store(sizeFromHeight(g.Y))
			}
			if ns := ctl.size.Load(); ns != size {
				size = ns
				outW, outH = fitScaled(srcW, srcH, rows-1, cols, size)
				fmt.Print(term.ClearScreen)
			}
			src := "+/-"
			if g.Present {
				src = "✋"
			}
			hud := fmt.Sprintf("\033[1;32m● LIVE\033[0m  %s   viewers: %d   char size: %dx (%s)   (q/esc to stop)\033[K\n",
				addr, hub.Viewers(), size, src)
			ascii := local.Render(render.Frame{Data: frame, Width: srcW, Height: srcH, BytesPerLine: stride}, outW, outH)
			fmt.Print(term.Home + hud + ascii)
		})
		if err != nil {
			if ctl.stop.Load() {
				break
			}
			return err
		}
		if rem := budget - time.Since(start); rem > 0 {
			time.Sleep(rem)
		}
	}
	return nil
}

// runViewer connects to a broadcasting host and displays its stream. No camera
// is opened.
func runViewer(addr string) error {
	rows, cols := term.Size()
	conn, err := stream.Connect(addr, cols, rows)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	defer conn.Close()

	ctl, cleanup := enterDisplay()
	defer cleanup()

	var buf []byte
	for !ctl.stop.Load() {
		// A short deadline lets the loop notice shutdown even if the host stalls.
		conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		frame, err := stream.ReadFrame(conn, buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			if ctl.stop.Load() {
				return nil
			}
			return fmt.Errorf("stream ended: %w", err)
		}
		buf = frame
		fmt.Print(term.Home + string(frame))
	}
	return nil
}

// controls is the shared, goroutine-safe state the key reader and the render
// loop communicate through.
type controls struct {
	stop atomic.Bool  // shutdown requested
	size atomic.Int64 // character-size factor, 1 (finest) .. maxCharSize
}

// enterDisplay wires up signal/key handling and switches the terminal into a
// clean full-screen drawing state. The returned cleanup restores everything and
// must be deferred. controls.stop becomes true on Ctrl+C, SIGTERM, q or Esc;
// controls.size is nudged by the +/- keys.
func enterDisplay() (*controls, func()) {
	ctl := &controls{}
	ctl.size.Store(1)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctl.stop.Store(true)
	}()

	restore, rawOK := term.RawMode()
	if rawOK {
		go watchKeys(ctl)
	}

	fmt.Print(term.ClearScreen + term.HideCursor)
	return ctl, func() {
		fmt.Print(term.ShowCursor + term.Home + term.ClearScreen)
		restore()
	}
}

// watchKeys reads stdin (in raw mode), requests shutdown on Esc or q, and
// adjusts the character size on +/- (a manual fallback for the hand gesture).
func watchKeys(ctl *controls) {
	buf := make([]byte, 8)
	for !ctl.stop.Load() {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		for _, b := range buf[:n] {
			switch b {
			case 0x1b, 'q', 'Q':
				ctl.stop.Store(true)
				return
			case '+', '=': // '=' is the unshifted '+' on most layouts
				bumpSize(ctl, +1)
			case '-', '_':
				bumpSize(ctl, -1)
			}
		}
	}
}

// bumpSize adjusts the character-size factor by delta, clamped to [1, maxCharSize].
func bumpSize(ctl *controls, delta int64) {
	s := ctl.size.Load() + delta
	if s < 1 {
		s = 1
	}
	if s > maxCharSize {
		s = maxCharSize
	}
	ctl.size.Store(s)
}
