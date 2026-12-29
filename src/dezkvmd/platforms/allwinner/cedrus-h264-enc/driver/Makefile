# SPDX-License-Identifier: GPL-2.0
# Out-of-tree build of the cedrus driver with the H.264 encoder, see ../README.md
ifneq ($(KERNELRELEASE),)

obj-m := sunxi-cedrus.o

sunxi-cedrus-y := cedrus.o cedrus_video.o cedrus_hw.o cedrus_dec.o \
		  cedrus_mpeg2.o cedrus_h264.o cedrus_h265.o \
		  cedrus_vp8.o cedrus_enc_h264.o

else

KDIR ?= /lib/modules/$(shell uname -r)/build

modules clean:
	$(MAKE) -C $(KDIR) M=$(CURDIR) $@

.PHONY: modules clean
.DEFAULT_GOAL := modules

endif
