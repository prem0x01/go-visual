package v4l2

import "unsafe"

// V4L2 enum/flag values used by this program (linux/videodev2.h).
const (
	bufTypeVideoCapture = 1 // V4L2_BUF_TYPE_VIDEO_CAPTURE
	memoryMMAP          = 1 // V4L2_MEMORY_MMAP
	fieldNone           = 1 // V4L2_FIELD_NONE (progressive)

	// Capability flags we care about.
	capVideoCapture = 0x00000001 // V4L2_CAP_VIDEO_CAPTURE
	capStreaming    = 0x04000000 // V4L2_CAP_STREAMING
)

// fourcc packs four ASCII bytes into a V4L2 pixel-format code.
func fourcc(a, b, c, d byte) uint32 {
	return uint32(a) | uint32(b)<<8 | uint32(c)<<16 | uint32(d)<<24
}

// pixFmtYUYV is packed YUV 4:2:2 (Y0 U0 Y1 V0). The luma byte of every pixel —
// i.e. its brightness — is at even offsets, which is all we need for grayscale.
var pixFmtYUYV = fourcc('Y', 'U', 'Y', 'V')

// fourccString renders a pixel-format code back to its 4-char name for errors.
func fourccString(f uint32) string {
	return string([]byte{byte(f), byte(f >> 8), byte(f >> 16), byte(f >> 24)})
}

// --- Kernel ABI structs. Field order, types, and padding mirror the C structs
// exactly; sizes are taken with unsafe.Sizeof so the ioctl numbers stay correct.

type v4l2Capability struct {
	driver       [16]byte
	card         [32]byte
	busInfo      [32]byte
	version      uint32
	capabilities uint32
	deviceCaps   uint32
	_            [3]uint32
}

// v4l2PixFormat overlays the union inside v4l2Format (the single-plane variant).
type v4l2PixFormat struct {
	width        uint32
	height       uint32
	pixelformat  uint32
	field        uint32
	bytesperline uint32
	sizeimage    uint32
	colorspace   uint32
	priv         uint32
	flags        uint32
	encoding     uint32 // ycbcr_enc / hsv_enc union
	quantization uint32
	xferFunc     uint32
}

// v4l2Format keeps the kernel's layout: a u32 type, then an 8-byte-aligned 200
// byte union. We address the union's first member through pix().
type v4l2Format struct {
	typ uint32
	_   [4]byte
	raw [200]byte
}

func (f *v4l2Format) pix() *v4l2PixFormat {
	return (*v4l2PixFormat)(unsafe.Pointer(&f.raw[0]))
}

type v4l2RequestBuffers struct {
	count        uint32
	typ          uint32
	memory       uint32
	capabilities uint32
	flags        uint8
	_            [3]uint8
}

type timeval struct {
	sec  int64
	usec int64
}

type v4l2Timecode struct {
	typ      uint32
	flags    uint32
	frames   uint8
	seconds  uint8
	minutes  uint8
	hours    uint8
	userbits [4]uint8
}

type v4l2Buffer struct {
	index     uint32
	typ       uint32
	bytesused uint32
	flags     uint32
	field     uint32
	_         [4]byte // align timestamp to 8 bytes
	timestamp timeval
	timecode  v4l2Timecode
	sequence  uint32
	memory    uint32
	m         uint64 // union: offset (MMAP) / userptr / planes / fd
	length    uint32
	reserved2 uint32
	requestFD int32
	_         [4]byte // tail padding to 8-byte struct alignment
}

// ioctl request numbers, sized from the structs above. 'V' (0x56) is the V4L2
// type byte.
var (
	vidiocQueryCap  = ior('V', 0, unsafe.Sizeof(v4l2Capability{}))
	vidiocSFmt      = iowr('V', 5, unsafe.Sizeof(v4l2Format{}))
	vidiocReqBufs   = iowr('V', 8, unsafe.Sizeof(v4l2RequestBuffers{}))
	vidiocQueryBuf  = iowr('V', 9, unsafe.Sizeof(v4l2Buffer{}))
	vidiocQBuf      = iowr('V', 15, unsafe.Sizeof(v4l2Buffer{}))
	vidiocDQBuf     = iowr('V', 17, unsafe.Sizeof(v4l2Buffer{}))
	vidiocStreamOn  = iow('V', 18, unsafe.Sizeof(int32(0)))
	vidiocStreamOff = iow('V', 19, unsafe.Sizeof(int32(0)))
)
