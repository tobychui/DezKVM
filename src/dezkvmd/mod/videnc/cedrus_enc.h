/*
	cedrus_enc.h - minimal V4L2 client for the Allwinner "cedrus" H.264
	encoder, see cedrus.go. Functions return 0 or a negative errno.
*/
#ifndef DEZKVM_CEDRUS_ENC_H
#define DEZKVM_CEDRUS_ENC_H

#include <stddef.h>
#include <stdint.h>

struct cedrus_enc {
	int fd;
	uint32_t width, height;	/* visible picture */
	uint32_t stride, lines;	/* coded picture, multiples of 16 */
	uint8_t *in, *out;	/* mapped NV12 input / H.264 output buffer */
	size_t in_len, out_len;
	const char *step;	/* what failed, for error messages */
};

int cedrus_enc_open(struct cedrus_enc *e, const char *path,
		    uint32_t width, uint32_t height, uint32_t fps);
void cedrus_enc_load(struct cedrus_enc *e, const uint8_t *yuv422p);
int cedrus_enc_encode(struct cedrus_enc *e, int qp, int key, uint32_t *size);
void cedrus_enc_close(struct cedrus_enc *e);

/* Full range planar 4:2:2 to limited range NV12, padded to stride x lines. */
void cedrus_convert(uint8_t *nv12, uint32_t stride, uint32_t lines,
		    const uint8_t *yuv422p, uint32_t width, uint32_t height);

#endif
