//go:build linux && cgo

/*
	cedrus_enc.c - see cedrus.go

	One input and one output buffer, one frame at a time: the encoder needs
	~12 ms for a 1080p frame, so queueing more would only add latency.
*/

#include "cedrus_enc.h"

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>

#include <linux/videodev2.h>

/* The driver's own watchdog returns a hung frame after 2 seconds. */
#define FRAME_TIMEOUT_MS 2500

static int xioctl(int fd, unsigned long req, void *arg)
{
	int ret;

	do {
		ret = ioctl(fd, req, arg);
	} while (ret < 0 && errno == EINTR);

	return ret < 0 ? -errno : 0;
}

static int set_ctrl(struct cedrus_enc *e, uint32_t id, int32_t value)
{
	struct v4l2_control c = { .id = id, .value = value };

	return xioctl(e->fd, VIDIOC_S_CTRL, &c);
}

/* Lowest H.264 level for the picture size and rate (table A-1). */
static int32_t h264_level(uint32_t mbs, uint32_t fps)
{
	static const struct { uint32_t mbs, rate; int32_t level; } levels[] = {
		{ 1620, 40500, V4L2_MPEG_VIDEO_H264_LEVEL_3_0 },
		{ 3600, 108000, V4L2_MPEG_VIDEO_H264_LEVEL_3_1 },
		{ 5120, 216000, V4L2_MPEG_VIDEO_H264_LEVEL_3_2 },
		{ 8192, 245760, V4L2_MPEG_VIDEO_H264_LEVEL_4_0 },
		{ 8704, 522240, V4L2_MPEG_VIDEO_H264_LEVEL_4_2 },
		{ 22080, 589824, V4L2_MPEG_VIDEO_H264_LEVEL_5_0 },
	};

	for (size_t i = 0; i < sizeof(levels) / sizeof(levels[0]); i++)
		if (mbs <= levels[i].mbs && mbs * fps <= levels[i].rate)
			return levels[i].level;

	return V4L2_MPEG_VIDEO_H264_LEVEL_5_1;
}

static int map_buffer(struct cedrus_enc *e, uint32_t type, uint8_t **mem,
		      size_t *len)
{
	struct v4l2_requestbuffers req = {
		.count = 1, .type = type, .memory = V4L2_MEMORY_MMAP,
	};
	struct v4l2_buffer buf = { .type = type, .memory = V4L2_MEMORY_MMAP };
	void *p;
	int ret;

	ret = xioctl(e->fd, VIDIOC_REQBUFS, &req);
	if (ret)
		return ret;
	ret = xioctl(e->fd, VIDIOC_QUERYBUF, &buf);
	if (ret)
		return ret;

	p = mmap(NULL, buf.length, PROT_READ | PROT_WRITE, MAP_SHARED, e->fd,
		 buf.m.offset);
	if (p == MAP_FAILED)
		return -errno;

	*mem = p;
	*len = buf.length;
	return 0;
}

int cedrus_enc_open(struct cedrus_enc *e, const char *path,
		    uint32_t width, uint32_t height, uint32_t fps)
{
	uint32_t out = V4L2_BUF_TYPE_VIDEO_OUTPUT;
	uint32_t cap = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	struct v4l2_format fmt = { .type = out };
	struct v4l2_format coded = { .type = cap };
	struct v4l2_streamparm parm = { .type = out };
	struct v4l2_selection sel = {
		.type = out, .target = V4L2_SEL_TGT_CROP,
		.r = { .width = width, .height = height },
	};
	int ret;

	memset(e, 0, sizeof(*e));
	e->width = width;
	e->height = height;

	e->step = "open";
	e->fd = open(path, O_RDWR | O_NONBLOCK | O_CLOEXEC);
	if (e->fd < 0)
		return -errno;

	e->step = "set input format";
	fmt.fmt.pix.width = width;
	fmt.fmt.pix.height = height;
	fmt.fmt.pix.pixelformat = V4L2_PIX_FMT_NV12;
	fmt.fmt.pix.field = V4L2_FIELD_NONE;
	ret = xioctl(e->fd, VIDIOC_S_FMT, &fmt);
	if (ret)
		goto fail;
	e->stride = fmt.fmt.pix.bytesperline;
	e->lines = fmt.fmt.pix.height;
	if (fmt.fmt.pix.pixelformat != V4L2_PIX_FMT_NV12 ||
	    e->stride < width || e->lines < height) {
		ret = -EINVAL;
		goto fail;
	}

	e->step = "set output format";
	coded.fmt.pix.width = width;
	coded.fmt.pix.height = height;
	coded.fmt.pix.pixelformat = V4L2_PIX_FMT_H264;
	ret = xioctl(e->fd, VIDIOC_S_FMT, &coded);
	if (ret)
		goto fail;

	/* 1080 lines are coded as 1088, tell the player to hide the rest */
	e->step = "set crop";
	ret = xioctl(e->fd, VIDIOC_S_SELECTION, &sel);
	if (ret)
		goto fail;

	e->step = "set frame rate";
	parm.parm.output.timeperframe.numerator = 1;
	parm.parm.output.timeperframe.denominator = fps;
	ret = xioctl(e->fd, VIDIOC_S_PARM, &parm);
	if (ret)
		goto fail;

	/* The caller picks the QP of every frame and when to send a keyframe */
	e->step = "set encoder controls";
	if ((ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_H264_PROFILE,
			    V4L2_MPEG_VIDEO_H264_PROFILE_CONSTRAINED_BASELINE)) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_H264_LEVEL,
			    h264_level((e->stride / 16) * (e->lines / 16), fps))) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_H264_CHROMA_QP_INDEX_OFFSET, 0)) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_H264_MIN_QP, 0)) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_H264_MAX_QP, 51)) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_PREPEND_SPSPPS_TO_IDR, 1)) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_GOP_CLOSURE, 1)) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_GOP_SIZE, 65535)))
		goto fail;

	e->step = "allocate buffers";
	ret = map_buffer(e, out, &e->in, &e->in_len);
	if (ret)
		goto fail;
	ret = map_buffer(e, cap, &e->out, &e->out_len);
	if (ret)
		goto fail;
	if (e->in_len < (size_t)e->stride * e->lines * 3 / 2) {
		ret = -EINVAL;
		goto fail;
	}

	e->step = "start streaming";
	ret = xioctl(e->fd, VIDIOC_STREAMON, &cap);
	if (ret)
		goto fail;
	ret = xioctl(e->fd, VIDIOC_STREAMON, &out);
	if (ret)
		goto fail;

	return 0;

fail:
	cedrus_enc_close(e);
	return ret;
}

/* Closing the device also stops the stream and frees its buffers. */
void cedrus_enc_close(struct cedrus_enc *e)
{
	if (e->in)
		munmap(e->in, e->in_len);
	if (e->out)
		munmap(e->out, e->out_len);
	if (e->fd >= 0)
		close(e->fd);
	e->in = e->out = NULL;
	e->fd = -1;
}

static int dequeue(struct cedrus_enc *e, uint32_t type, struct v4l2_buffer *buf)
{
	struct pollfd p = {
		.fd = e->fd,
		.events = type == V4L2_BUF_TYPE_VIDEO_CAPTURE ? POLLIN : POLLOUT,
	};
	int ret;

	for (;;) {
		memset(buf, 0, sizeof(*buf));
		buf->type = type;
		buf->memory = V4L2_MEMORY_MMAP;
		ret = xioctl(e->fd, VIDIOC_DQBUF, buf);
		if (ret != -EAGAIN)
			return ret;

		ret = poll(&p, 1, FRAME_TIMEOUT_MS);
		if (ret == 0)
			return -ETIMEDOUT;
		if (ret < 0 && errno != EINTR)
			return -errno;
	}
}

/*
 * Encode the loaded picture. It stays loaded, so it can be encoded again with
 * another QP. -EIO means the hardware rejected this frame only (e.g. it did
 * not fit the output buffer), the driver then starts over with a keyframe.
 */
int cedrus_enc_encode(struct cedrus_enc *e, int qp, int key, uint32_t *size)
{
	struct v4l2_buffer in = {
		.type = V4L2_BUF_TYPE_VIDEO_OUTPUT, .memory = V4L2_MEMORY_MMAP,
		.bytesused = e->stride * e->lines * 3 / 2,
		.field = V4L2_FIELD_NONE,
	};
	struct v4l2_buffer out = {
		.type = V4L2_BUF_TYPE_VIDEO_CAPTURE, .memory = V4L2_MEMORY_MMAP,
	};
	int ret;

	e->step = "set frame controls";
	if ((ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_H264_I_FRAME_QP, qp)) ||
	    (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_H264_P_FRAME_QP, qp)) ||
	    (key && (ret = set_ctrl(e, V4L2_CID_MPEG_VIDEO_FORCE_KEY_FRAME, 1))))
		return ret;

	e->step = "queue frame";
	if ((ret = xioctl(e->fd, VIDIOC_QBUF, &out)) ||
	    (ret = xioctl(e->fd, VIDIOC_QBUF, &in)))
		return ret;

	e->step = "encode frame";
	if ((ret = dequeue(e, V4L2_BUF_TYPE_VIDEO_CAPTURE, &out)) ||
	    (ret = dequeue(e, V4L2_BUF_TYPE_VIDEO_OUTPUT, &in)))
		return ret;
	if ((out.flags & V4L2_BUF_FLAG_ERROR) || out.bytesused == 0 ||
	    out.bytesused > e->out_len)
		return -EIO;

	*size = out.bytesused;
	return 0;
}

void cedrus_enc_load(struct cedrus_enc *e, const uint8_t *yuv422p)
{
	cedrus_convert(e->in, e->stride, e->lines, yuv422p, e->width, e->height);
}

/* x / 255, rounded, for x <= 65151 */
static inline uint8_t div255(uint16_t x)
{
	x += 128;
	return (uint16_t)(x + (x >> 8)) >> 8;
}

/*
 * The loops are plain C that gcc turns into SIMD code: ~5 ms per 1080p frame
 * on a Cortex-A53, where ffmpeg's scaler needs ~100 ms. The destination is
 * uncached memory, so it is only ever written, in order.
 */
void cedrus_convert(uint8_t *nv12, uint32_t stride, uint32_t lines,
		    const uint8_t *yuv422p, uint32_t width, uint32_t height)
{
	const uint32_t cw = width / 2;
	const uint8_t *src_u = yuv422p + (size_t)width * height;
	const uint8_t *src_v = src_u + (size_t)cw * height;

	for (uint32_t y = 0; y < lines; y++) {
		const uint32_t sy = y < height ? y : height - 1;
		const uint8_t *restrict s = yuv422p + (size_t)sy * width;
		uint8_t *restrict d = nv12 + (size_t)y * stride;

		for (uint32_t x = 0; x < width; x++)
			d[x] = 16 + div255(s[x] * 219);
		if (stride > width)
			memset(d + width, 16 + div255(s[width - 1] * 219),
			       stride - width);
	}

	nv12 += (size_t)stride * lines;
	for (uint32_t y = 0; y < lines / 2; y++) {
		const uint32_t sy = y < height / 2 ? y : height / 2 - 1;
		const uint8_t *restrict u0 = src_u + (size_t)sy * 2 * cw;
		const uint8_t *restrict v0 = src_v + (size_t)sy * 2 * cw;
		const uint8_t *restrict u1 = u0 + cw;
		const uint8_t *restrict v1 = v0 + cw;
		uint8_t *restrict d = nv12 + (size_t)y * stride;

		/* 128 + (c - 128) * 224 / 255 = (c * 224 + 3968) / 255 */
		for (uint32_t x = 0; x < cw; x++) {
			d[2 * x] = div255(((u0[x] + u1[x] + 1) >> 1) * 224 + 3968);
			d[2 * x + 1] = div255(((v0[x] + v1[x] + 1) >> 1) * 224 + 3968);
		}
		for (uint32_t x = width; x < stride; x++)
			d[x] = d[x % 2 ? width - 1 : width - 2];
	}
}
