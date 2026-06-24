# go-visual

A real-time webcam → terminal ASCII renderer written in **pure Go, with zero
external dependencies**. It talks to the camera directly through Linux
**Video4Linux2** `ioctl`/`mmap` syscalls — no `gocv`, no OpenCV, no cgo.

## How it works

1. **Capture** (`internal/v4l2`) — opens `/dev/video0`, negotiates a **YUYV**
   format, requests memory-mapped buffers, and streams frames via
   `VIDIOC_DQBUF`/`VIDIOC_QBUF`. All ioctl request numbers are computed from the
   kernel struct sizes, and verified against the canonical V4L2 values in
   `abi_test.go`.
2. **Render** (`internal/render`) — YUYV stores each pixel's brightness (luma/Y)
   at even byte offsets and chroma (U/V) alongside, so both grayscale and color
   are free. Each terminal cell averages a block of source pixels, then:
   - **auto-contrast** stretches the luma histogram to fill the whole ramp
     (temporally smoothed so it doesn't pump), with a **gamma** curve — this is
     the main legibility win;
   - the brightness picks a glyph from an empty→full **ramp** (bright = dense);
   - in **color** mode the averaged U/V are converted (BT.601 YUV→RGB) and
     emitted as 24-bit ANSI, run-length coded so a color is only re-sent when it
     changes.
   Vertical resolution is halved to correct for tall terminal cells, and the
   image is mirrored for a natural selfie view.
3. **Display** (`internal/term`) — queries the window size, switches stdin to
   raw mode for instant key reads, and redraws by homing the cursor (`\033[H`)
   instead of clearing — so there is no flicker.

## Terminal video streaming

The rendered frames are just strings, so they stream over a plain TCP socket
(`internal/stream`). One host broadcasts its webcam; any number of viewers watch
it live in their own terminals — over LAN, or over the internet via an SSH
tunnel. Each viewer is rendered to **its own terminal size**, negotiated on
connect.

```bash
# On the machine with the webcam:
go-visual -serve :9000          # shows a local preview + a "● LIVE / viewers: N" HUD

# On any other machine (no webcam needed):
go-visual -connect HOST:9000
```

Over SSH, forward the port and connect to localhost:

```bash
ssh -L 9000:localhost:9000 user@host    # then: go-visual -connect localhost:9000
```

Viewers always get the latest frame (slow links just drop stale frames), the
image is un-mirrored for them (mirroring is only natural for your own preview),
and the host keeps running as viewers come and go.

**Protocol:** the viewer sends a 9-byte handshake (`magic` + version + its
cols/rows), then the host streams length-prefixed payloads, each a ready-to-print
ANSI frame.

## Requirements

- Linux with a V4L2 webcam at `/dev/video0`
- Go 1.21+ (uses the built-in `min`/`max`)
- Your user must have read access to the device (typically the `video` group):
  `sudo usermod -aG video "$USER"` then re-login.

## Build & run

```bash
cd go-visual
go build -o go-visual .
./go-visual                 # or: go run .
```

Quit with **Ctrl+C**, **Esc**, or **q**. Make the terminal font small / window
large for more detail.

## Flags

```
-device    V4L2 device path                       (default /dev/video0)
-width     requested capture width                (default 640, driver may adjust)
-height    requested capture height               (default 480, driver may adjust)
-fps       target frames per second               (default 30)
-ramp      character set: detailed|blocks|simple  (default detailed)
-color     24-bit ANSI color output               (default true)
-contrast  auto-stretch contrast for clarity      (default true)
-mirror    mirror horizontally (selfie view)      (default true)
-gamma     >1 brightens midtones, <1 darkens      (default 1.2)
-invert    flip ramp (light terminals / negative) (default false)
-serve     broadcast to TCP viewers, e.g. :9000   (host mode)
-connect   view a remote stream at host:port      (viewer mode, no camera)
```

### Tips for the best image

- `-ramp blocks -color` looks the most photo-like (solid Unicode blocks + color).
- Make the terminal font small and the window large for more resolution.
- Use a 24-bit-color-capable terminal (most modern ones: kitty, alacritty,
  wezterm, GNOME Terminal, iTerm2). Add `-color=false` for a mono ASCII look.
- Tweak `-gamma` (try `0.8`–`1.6`) if your lighting is too dark or washed out.

## Test

```bash
go test ./...   # verifies kernel-ABI struct sizes and ioctl numbers
```

> Portability: this is Linux-only by design, since it speaks the V4L2 kernel
> ABI directly. macOS/Windows would need AVFoundation/Media Foundation backends.
