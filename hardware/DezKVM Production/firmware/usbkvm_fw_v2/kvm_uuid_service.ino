/*
  kvm_uuid_service.ino
  author: tobychui

  This file contains code that uniquely
  identify a USB-KVM downstream device for
  multi-device setups.

  When reflashing an existing unit, keep its old UUID here:
  dezkvmd stores per-device preferences under this UUID.

  v2 reply: framed GET_UUID, see PROTOCOL.md
  v1 reply (bare 'u'): <Length> 0x62 <UUID String>
*/

#define DEVICE_UUID "11b3d1b4-1b34-463e-94c0-40bf3031d2a0" //UUIDv4, Change this UUID for each device

__code char device_uuid[] = DEVICE_UUID;

//uuid_emit writes the 36 UUID characters into the current v2 reply
void uuid_emit() {
  for (uint8_t i = 0; i < 36; i++) {
    tx_byte((uint8_t)device_uuid[i]);
  }
}

//send_legacy_uuid answers a bare 'u' with the v1 reply format
void send_legacy_uuid() {
  watchdog_feed();
  USBSerial_write(0x25); //Length byte
  USBSerial_write(0x62); //Command identifier
  for (uint8_t i = 0; i < 36; i++) {
    watchdog_feed();
    USBSerial_write(device_uuid[i]);
  }
  USBSerial_flush();
}
