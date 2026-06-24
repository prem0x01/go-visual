// Package v4l2 is a minimal, dependency-free Video4Linux2 client. It opens a
// capture device, negotiates a YUYV format, and streams frames using
// memory-mapped buffers — all through raw ioctl(2)/mmap(2) syscalls.
package v4l2

import (
	"fmt"
	"syscall"
	"unsafe"
)

// Device is an open V4L2 capture device with its mmap'd frame buffers.
type Device struct {
	fd           int
	width        int
	height       int
	bytesPerLine int
	buffers      [][]byte
	streaming    bool
}

// Open opens the capture device at path (e.g. /dev/video0) and verifies it can
// stream video.
func Open(path string) (*Device, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	d := &Device{fd: fd}

	var cap v4l2Capability
	if err := ioctl(fd, vidiocQueryCap, unsafe.Pointer(&cap)); err != nil {
		d.Close()
		return nil, fmt.Errorf("VIDIOC_QUERYCAP: %w", err)
	}
	caps := cap.capabilities
	if cap.deviceCaps != 0 {
		caps = cap.deviceCaps
	}
	if caps&capVideoCapture == 0 {
		d.Close()
		return nil, fmt.Errorf("%s is not a video-capture device", path)
	}
	if caps&capStreaming == 0 {
		d.Close()
		return nil, fmt.Errorf("%s does not support streaming I/O", path)
	}
	return d, nil
}

// SetFormat asks the driver for a YUYV frame of the given size. The driver may
// return a nearby supported size, so call Width/Height afterwards for the
// values actually in effect.
func (d *Device) SetFormat(width, height int) error {
	var f v4l2Format
	f.typ = bufTypeVideoCapture
	pix := f.pix()
	pix.width = uint32(width)
	pix.height = uint32(height)
	pix.pixelformat = pixFmtYUYV
	pix.field = fieldNone

	if err := ioctl(d.fd, vidiocSFmt, unsafe.Pointer(&f)); err != nil {
		return fmt.Errorf("VIDIOC_S_FMT: %w", err)
	}
	if pix.pixelformat != pixFmtYUYV {
		return fmt.Errorf("driver refused YUYV, offered %q", fourccString(pix.pixelformat))
	}
	d.width = int(pix.width)
	d.height = int(pix.height)
	d.bytesPerLine = int(pix.bytesperline)
	if d.bytesPerLine == 0 {
		d.bytesPerLine = d.width * 2 // YUYV is 2 bytes/pixel
	}
	return nil
}

// Start requests and mmaps a small ring of buffers, enqueues them, and turns the
// stream on.
func (d *Device) Start() error {
	var req v4l2RequestBuffers
	req.count = 4
	req.typ = bufTypeVideoCapture
	req.memory = memoryMMAP
	if err := ioctl(d.fd, vidiocReqBufs, unsafe.Pointer(&req)); err != nil {
		return fmt.Errorf("VIDIOC_REQBUFS: %w", err)
	}
	if req.count < 2 {
		return fmt.Errorf("insufficient buffer memory (got %d)", req.count)
	}

	d.buffers = make([][]byte, req.count)
	for i := uint32(0); i < req.count; i++ {
		var buf v4l2Buffer
		buf.index = i
		buf.typ = bufTypeVideoCapture
		buf.memory = memoryMMAP
		if err := ioctl(d.fd, vidiocQueryBuf, unsafe.Pointer(&buf)); err != nil {
			return fmt.Errorf("VIDIOC_QUERYBUF[%d]: %w", i, err)
		}
		// For MMAP memory, m holds the buffer's offset into the device file.
		mem, err := syscall.Mmap(d.fd, int64(uint32(buf.m)), int(buf.length),
			syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
		if err != nil {
			return fmt.Errorf("mmap buffer %d: %w", i, err)
		}
		d.buffers[i] = mem

		if err := ioctl(d.fd, vidiocQBuf, unsafe.Pointer(&buf)); err != nil {
			return fmt.Errorf("VIDIOC_QBUF[%d]: %w", i, err)
		}
	}

	typ := int32(bufTypeVideoCapture)
	if err := ioctl(d.fd, vidiocStreamOn, unsafe.Pointer(&typ)); err != nil {
		return fmt.Errorf("VIDIOC_STREAMON: %w", err)
	}
	d.streaming = true
	return nil
}

// Capture dequeues the next filled buffer, hands its bytes to fn, then returns
// the buffer to the driver. fn must not retain the slice past its return — the
// kernel reuses that memory once the buffer is re-queued.
func (d *Device) Capture(fn func(frame []byte)) error {
	var buf v4l2Buffer
	buf.typ = bufTypeVideoCapture
	buf.memory = memoryMMAP
	if err := ioctl(d.fd, vidiocDQBuf, unsafe.Pointer(&buf)); err != nil {
		return fmt.Errorf("VIDIOC_DQBUF: %w", err)
	}
	fn(d.buffers[buf.index][:buf.bytesused])
	if err := ioctl(d.fd, vidiocQBuf, unsafe.Pointer(&buf)); err != nil {
		return fmt.Errorf("VIDIOC_QBUF: %w", err)
	}
	return nil
}

// Close turns the stream off, unmaps every buffer, and closes the device. It is
// safe to call more than once and on a partially-initialised device.
func (d *Device) Close() error {
	if d.streaming {
		typ := int32(bufTypeVideoCapture)
		_ = ioctl(d.fd, vidiocStreamOff, unsafe.Pointer(&typ))
		d.streaming = false
	}
	for _, b := range d.buffers {
		if b != nil {
			_ = syscall.Munmap(b)
		}
	}
	d.buffers = nil
	if d.fd >= 0 {
		err := syscall.Close(d.fd)
		d.fd = -1
		return err
	}
	return nil
}

// Width returns the negotiated frame width in pixels.
func (d *Device) Width() int { return d.width }

// Height returns the negotiated frame height in pixels.
func (d *Device) Height() int { return d.height }

// BytesPerLine returns the stride of one image row in bytes.
func (d *Device) BytesPerLine() int { return d.bytesPerLine }
