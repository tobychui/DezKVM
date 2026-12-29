// SPDX-License-Identifier: GPL-2.0
/*
 * Userspace check of the encoder's buffer arithmetic.
 *
 * The video engine has no IOMMU on the Orange Pi 6.1 kernel, so a wrong size
 * or address ends up in physical memory. static_test.sh extracts the functions
 * below from the driver source into extracted.h, and this program runs them
 * for every frame size the driver accepts. Nothing is loaded into the kernel.
 */
#include <linux/videodev2.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

typedef uint8_t u8;
typedef uint32_t u32;
typedef uint64_t u64;
typedef uint64_t dma_addr_t;

#define U32_MAX			UINT32_MAX
#define SZ_4K			0x1000
#define SZ_64K			0x10000
#define GFP_KERNEL		0
#define CEDRUS_DMA_ATTRS	0
#define ENOMEM			12
#define ALIGN(x, a)		(((x) + ((a) - 1)) & ~((__typeof__(x))(a) - 1))
#define ALIGN_DOWN(x, a)	((x) & ~((__typeof__(x))(a) - 1))
#define PAGE_ALIGN(x)		ALIGN(x, SZ_4K)
#define IS_ALIGNED(x, a)	(((x) & ((__typeof__(x))(a) - 1)) == 0)
#define DIV_ROUND_UP(n, d)	(((n) + (d) - 1) / (d))
#define max_t(t, a, b)		((t)(a) > (t)(b) ? (t)(a) : (t)(b))

struct cedrus_dev { u8 enc_addr_shift; };
struct cedrus_ctx {
	struct cedrus_dev *dev;
	struct v4l2_pix_format src_fmt;
};

static void *cedrus_dma_alloc(struct cedrus_dev *dev, size_t size,
			      dma_addr_t *dma, int gfp, unsigned long attrs)
{
	*dma = 0x80000000;
	return size ? (void *)1 : NULL;
}

static u32 fit(u32 v, u32 min, u32 max, u32 step)
{
	v = v < min ? min : v > max ? max : v;
	return ALIGN(v, step);
}

static void v4l2_apply_frmsize_constraints(u32 *w, u32 *h,
					   const struct v4l2_frmsize_stepwise *s)
{
	*w = fit(*w, s->min_width, s->max_width, s->step_width);
	*h = fit(*h, s->min_height, s->max_height, s->step_height);
}

#include "extracted.h"

static unsigned long checks, failures;

#define CHECK(cond, fmt, ...) do {					\
	checks++;							\
	if (!(cond) && failures++ < 10)					\
		printf("FAIL %s: " fmt "\n", #cond, ##__VA_ARGS__);	\
} while (0)

static void check_size(struct cedrus_ctx *ctx, u32 w, u32 h, u32 stride)
{
	struct cedrus_enc_h264_buffer buf = { 0 };
	struct v4l2_pix_format *pix = &ctx->src_fmt;
	u64 luma, coded;

	pix->width = w;
	pix->height = h;
	pix->bytesperline = stride;
	cedrus_enc_prepare_src_fmt(pix);

	CHECK(pix->width >= 16 && pix->width <= 4096 && !(pix->width % 16), "%ux%u", w, h);
	CHECK(pix->height >= 16 && pix->height <= 4096 && !(pix->height % 16), "%ux%u", w, h);
	CHECK(pix->bytesperline >= pix->width && !(pix->bytesperline % 16), "%ux%u/%u", w, h, stride);
	CHECK(pix->sizeimage == (u64)pix->bytesperline * pix->height * 3 / 2,
	      "input buffer size overflow at %ux%u/%u", w, h, stride);

	CHECK(cedrus_enc_h264_buffer_setup(ctx, &buf) == 0, "%ux%u", w, h);
	luma = (u64)pix->width * pix->height;
	CHECK(buf.rec_luma_size >= luma, "%ux%u", w, h);
	CHECK(buf.rec_chroma_size >= luma / 2, "%ux%u", w, h);
	CHECK(buf.rec_size >= (u64)buf.rec_luma_size + buf.rec_chroma_size, "%ux%u", w, h);
	/* The hardware drops the low bits of the chroma plane address. */
	CHECK(!(buf.rec_luma_size & ((1u << ctx->dev->enc_addr_shift) - 1)), "%ux%u", w, h);
	CHECK(buf.subpix_size, "%ux%u", w, h);

	coded = cedrus_enc_coded_size(ctx, 0);
	CHECK(coded >= SZ_64K && coded * 8 <= U32_MAX, "%ux%u", w, h);
}

static void check_variant(u8 enc_addr_shift)
{
	struct cedrus_dev dev = { .enc_addr_shift = enc_addr_shift };
	struct cedrus_ctx ctx = { .dev = &dev };
	u32 w, h;

	for (w = 1; w <= 4112; w += w % 16 == 1 ? 15 : 1)
		for (h = 1; h <= 4112; h += h % 16 == 1 ? 15 : 1) {
			check_size(&ctx, w, h, 0);
			check_size(&ctx, w, h, w * 2 + 3);
		}
	check_size(&ctx, 0, 0, 0);
	check_size(&ctx, 1920, 1080, U32_MAX);
	check_size(&ctx, U32_MAX, U32_MAX, U32_MAX);
	CHECK(ctx.src_fmt.width == 4096, "oversized width not clamped");

	CHECK(cedrus_enc_coded_size(&ctx, 1) == SZ_64K, "small request");

	/* Buffer addresses: 32 bits, 256 byte aligned on H616, no wrap. */
	CHECK(cedrus_dma_usable(&dev, 0x80000000, SZ_4K), "normal");
	CHECK(cedrus_dma_usable(&dev, 0xfffff000, SZ_4K), "ends at 4 GiB");
	CHECK(!cedrus_dma_usable(&dev, 0xfffff000, SZ_4K + 1), "crosses 4 GiB");
	CHECK(!cedrus_dma_usable(&dev, 0x100000000ULL, SZ_4K), "above 4 GiB");
	CHECK(cedrus_dma_usable(&dev, 0x80000080, SZ_4K) == !enc_addr_shift, "misaligned");
	CHECK(!cedrus_dma_usable(&dev, 0x80000000, 0), "empty");
	CHECK(!cedrus_dma_usable(&dev, 0x80000000, SIZE_MAX), "size wraps");
}

int main(void)
{
	check_variant(8); /* H616 */
	check_variant(0); /* H3 */

	printf("%lu checks, %lu failed\n", checks, failures);
	return failures ? EXIT_FAILURE : EXIT_SUCCESS;
}
