/*
  DezKVM Production Form Factor
  AUX MCU Firmware v2 (stateless, framed protocol)

  Author: tobychui

  Upload Settings
  CH552G
  24Mhz (Internal)

  See PROTOCOL.md for the full protocol description.

  Design notes
  - The MCU only replies to requests, it never sends anything on its own
  - Every request and reply is framed: 0xA5 LEN CMD SEQ PAYLOAD CRC8
  - Timed actions (ATX button presses) are executed by the firmware itself
    with a hard upper limit, so a crashed host can never leave a button held
  - When the host closes the port (DTR drops) the buttons are released and the
    LED goes back to slow blink, so the host does not need to clean up
  - A partial frame is dropped after 50ms of silence and the hardware
    watchdog restarts the MCU if the main loop ever stops running
  - A bare 'u' outside a frame still returns the v1 UUID reply for discovery
*/
#include <Serial.h>

/* Build flags */
#define ENABLE_ATX_CTRL 1  //Enable ATX power control
#define ENABLE_WATCHDOG 1  //Restart the MCU if the main loop hangs for ~0.7s

/* Firmware version */
#define PROTO_VERSION 0x02
#define FW_VERSION_MAJOR 2
#define FW_VERSION_MINOR 0

/* Pins definations */
#define LED_PROG 14
#define ATX_PWR_LED 15
#define ATX_HDD_LED 16
#define ATX_RST_BTN 33
#define ATX_PWR_BTN 34
#define USB_MS_PWR 31  //Active high, set to HIGH to enable USB 5V power and LOW to disable
#define USB_MS_SW 30   //LOW = remote computer, HIGH = KVM

/* USB mass storage sides */
#define USB_SIDE_KVM 0x00
#define USB_SIDE_REMOTE 0x01
#define USB_SIDE_UNKNOWN 0xFF
#define USB_PWR_SW_PWR_DELAY 100  //ms
#define USB_PWR_SW_DATA_DELAY 10  //ms

/* LED modes, values are part of the protocol */
#define LED_MODE_OFF 0
#define LED_MODE_ON 1
#define LED_MODE_SLOW 2
#define LED_MODE_FAST 3
#define LED_SLOW_INTERVAL 1000  //ms
#define LED_FAST_INTERVAL 200   //ms

/* Frame format */
#define FRAME_SYNC 0xA5
#define FRAME_MIN_LEN 2
#define FRAME_MAX_LEN 40
#define FRAME_INTERBYTE_TIMEOUT 50  //ms
#define REPLY_FLAG 0x80

/* Commands */
#define CMD_PING 0x01
#define CMD_GET_UUID 0x02
#define CMD_GET_STATUS 0x03
#define CMD_SET_USB_SIDE 0x10
#define CMD_PULSE_POWER 0x20
#define CMD_PULSE_RESET 0x21
#define CMD_RELEASE_BUTTONS 0x22
#define CMD_SET_LED 0x30

/* Reply status codes */
#define STATUS_OK 0x00
#define STATUS_UNKNOWN_CMD 0x01
#define STATUS_BAD_ARG 0x02

/* GET_STATUS flag bits */
#define FLAG_PWR_LED 0x01
#define FLAG_HDD_LED 0x02
#define FLAG_USB_REMOTE 0x04
#define FLAG_PWR_BTN 0x08
#define FLAG_RST_BTN 0x10
#define FLAG_HOST_CONNECTED 0x20

/* ATX button limits */
#define BUTTON_MAX_DURATION 10000  //ms

/* Parser states */
#define RX_WAIT_SYNC 0
#define RX_WAIT_LEN 1
#define RX_WAIT_BODY 2
#define RX_WAIT_CRC 3

/* Runtime variables */
__xdata uint8_t rx_body[FRAME_MAX_LEN];  //CMD SEQ PAYLOAD
uint8_t rx_state = RX_WAIT_SYNC;
uint8_t rx_len = 0;
uint8_t rx_pos = 0;
uint8_t rx_crc = 0;
uint32_t rx_last_byte_time = 0;
uint8_t tx_crc = 0;

uint8_t usb_ms_side = USB_SIDE_UNKNOWN;
uint8_t led_mode = LED_MODE_SLOW;
bool led_blink_state = false;
uint32_t led_last_toggle = 0;
uint8_t host_connected = 0;
uint8_t reset_cause = 0;

uint8_t pwr_btn_active = 0;
uint32_t pwr_btn_start = 0;
uint16_t pwr_btn_duration = 0;
uint8_t rst_btn_active = 0;
uint32_t rst_btn_start = 0;
uint16_t rst_btn_duration = 0;

/* Function Prototypes */
uint8_t crc8_update(uint8_t crc, uint8_t data);
void parser_feed(uint8_t b);
void execute_frame();
void reply_begin(uint8_t cmd, uint8_t seq, uint8_t status, uint8_t payload_len);
void tx_byte(uint8_t b);
void reply_end();
void set_usb_side(uint8_t side);
void set_led_mode(uint8_t mode);
void service_led();
void service_buttons();
void service_host_link();
void release_all_buttons();
void watchdog_enable();
void watchdog_feed();
void uuid_emit();          //see kvm_uuid_service.ino
void send_legacy_uuid();   //see kvm_uuid_service.ino

/* CRC-8, poly 0x07, init 0x00 */
uint8_t crc8_update(uint8_t crc, uint8_t data) {
  uint8_t i;
  crc ^= data;
  for (i = 0; i < 8; i++) {
    if (crc & 0x80) {
      crc = (uint8_t)((crc << 1) ^ 0x07);
    } else {
      crc = (uint8_t)(crc << 1);
    }
  }
  return crc;
}

/* Watchdog */
void watchdog_enable() {
#ifdef ENABLE_WATCHDOG
  WDOG_COUNT = 0;
  SAFE_MOD = 0x55;
  SAFE_MOD = 0xAA;
  GLOBAL_CFG |= bWDOG_EN;
  SAFE_MOD = 0x00;
#endif
}

void watchdog_feed() {
#ifdef ENABLE_WATCHDOG
  WDOG_COUNT = 0;
#endif
}

/* Reply writer */
void tx_byte(uint8_t b) {
  //A write can wait up to 250ms when the host is slow to collect data,
  //keep the watchdog from firing during that wait
  watchdog_feed();
  tx_crc = crc8_update(tx_crc, b);
  USBSerial_write((char)b);
}

void reply_begin(uint8_t cmd, uint8_t seq, uint8_t status, uint8_t payload_len) {
  watchdog_feed();
  USBSerial_write((char)FRAME_SYNC);
  tx_crc = 0;
  tx_byte(3 + payload_len);  //LEN = CMD + SEQ + STATUS + payload
  tx_byte(cmd | REPLY_FLAG);
  tx_byte(seq);
  tx_byte(status);
}

void reply_end() {
  watchdog_feed();
  USBSerial_write((char)tx_crc);
  USBSerial_flush();
}

/* Frame parser */
void parser_feed(uint8_t b) {
  uint32_t now = millis();
  if (rx_state != RX_WAIT_SYNC && (now - rx_last_byte_time) > FRAME_INTERBYTE_TIMEOUT) {
    //Drop the partial frame, the host gave up on it
    rx_state = RX_WAIT_SYNC;
  }
  rx_last_byte_time = now;

  switch (rx_state) {
    case RX_WAIT_SYNC:
      if (b == FRAME_SYNC) {
        rx_state = RX_WAIT_LEN;
      } else if (b == 'u') {
        //v1 discovery request
        send_legacy_uuid();
      }
      break;
    case RX_WAIT_LEN:
      if (b < FRAME_MIN_LEN || b > FRAME_MAX_LEN) {
        //Invalid length, this byte might be the start of a new frame
        rx_state = (b == FRAME_SYNC) ? RX_WAIT_LEN : RX_WAIT_SYNC;
        break;
      }
      rx_len = b;
      rx_pos = 0;
      rx_crc = crc8_update(0, b);
      rx_state = RX_WAIT_BODY;
      break;
    case RX_WAIT_BODY:
      rx_body[rx_pos] = b;
      rx_pos++;
      rx_crc = crc8_update(rx_crc, b);
      if (rx_pos >= rx_len) {
        rx_state = RX_WAIT_CRC;
      }
      break;
    case RX_WAIT_CRC:
      rx_state = RX_WAIT_SYNC;
      if (b == rx_crc) {
        execute_frame();
      }
      //Frames with bad CRC are dropped, the host will retry
      break;
  }
}

/* Command execution */
void execute_frame() {
  uint8_t cmd = rx_body[0];
  uint8_t seq = rx_body[1];
  uint8_t payload_len = rx_len - 2;
  uint8_t flags;
  uint32_t uptime;
  uint16_t duration;

  switch (cmd) {
    case CMD_PING:
      reply_begin(cmd, seq, STATUS_OK, 4);
      tx_byte(PROTO_VERSION);
      tx_byte(FW_VERSION_MAJOR);
      tx_byte(FW_VERSION_MINOR);
#ifdef ENABLE_ATX_CTRL
      tx_byte(0x01);
#else
      tx_byte(0x00);
#endif
      reply_end();
      break;

    case CMD_GET_UUID:
      reply_begin(cmd, seq, STATUS_OK, 36);
      uuid_emit();
      reply_end();
      break;

    case CMD_GET_STATUS:
      flags = 0;
      if (digitalRead(ATX_PWR_LED)) flags |= FLAG_PWR_LED;
      if (digitalRead(ATX_HDD_LED)) flags |= FLAG_HDD_LED;
      if (usb_ms_side == USB_SIDE_REMOTE) flags |= FLAG_USB_REMOTE;
      if (pwr_btn_active) flags |= FLAG_PWR_BTN;
      if (rst_btn_active) flags |= FLAG_RST_BTN;
      if (host_connected) flags |= FLAG_HOST_CONNECTED;
      uptime = millis() / 1000;
      reply_begin(cmd, seq, STATUS_OK, 7);
      tx_byte(flags);
      tx_byte(led_mode);
      tx_byte(reset_cause);
      tx_byte((uint8_t)(uptime >> 24));
      tx_byte((uint8_t)(uptime >> 16));
      tx_byte((uint8_t)(uptime >> 8));
      tx_byte((uint8_t)uptime);
      reply_end();
      break;

    case CMD_SET_USB_SIDE:
      if (payload_len != 1 || rx_body[2] > USB_SIDE_REMOTE) {
        reply_begin(cmd, seq, STATUS_BAD_ARG, 0);
        reply_end();
        break;
      }
      set_usb_side(rx_body[2]);
      reply_begin(cmd, seq, STATUS_OK, 1);
      tx_byte(usb_ms_side);
      reply_end();
      break;

#ifdef ENABLE_ATX_CTRL
    case CMD_PULSE_POWER:
    case CMD_PULSE_RESET:
      if (payload_len != 2) {
        reply_begin(cmd, seq, STATUS_BAD_ARG, 0);
        reply_end();
        break;
      }
      duration = ((uint16_t)rx_body[2] << 8) | rx_body[3];
      if (duration > BUTTON_MAX_DURATION) {
        reply_begin(cmd, seq, STATUS_BAD_ARG, 0);
        reply_end();
        break;
      }
      if (cmd == CMD_PULSE_POWER) {
        if (duration == 0) {
          pwr_btn_active = 0;
          digitalWrite(ATX_PWR_BTN, LOW);
        } else {
          pwr_btn_active = 1;
          pwr_btn_start = millis();
          pwr_btn_duration = duration;
          digitalWrite(ATX_PWR_BTN, HIGH);
        }
      } else {
        if (duration == 0) {
          rst_btn_active = 0;
          digitalWrite(ATX_RST_BTN, LOW);
        } else {
          rst_btn_active = 1;
          rst_btn_start = millis();
          rst_btn_duration = duration;
          digitalWrite(ATX_RST_BTN, HIGH);
        }
      }
      reply_begin(cmd, seq, STATUS_OK, 0);
      reply_end();
      break;

    case CMD_RELEASE_BUTTONS:
      release_all_buttons();
      reply_begin(cmd, seq, STATUS_OK, 0);
      reply_end();
      break;
#endif /* ENABLE_ATX_CTRL */

    case CMD_SET_LED:
      if (payload_len != 1 || rx_body[2] > LED_MODE_FAST) {
        reply_begin(cmd, seq, STATUS_BAD_ARG, 0);
        reply_end();
        break;
      }
      set_led_mode(rx_body[2]);
      reply_begin(cmd, seq, STATUS_OK, 0);
      reply_end();
      break;

    default:
      reply_begin(cmd, seq, STATUS_UNKNOWN_CMD, 0);
      reply_end();
      break;
  }
}

/* USB mass storage switching */
void set_usb_side(uint8_t side) {
  if (side == usb_ms_side) {
    return;
  }
  watchdog_feed();
  digitalWrite(USB_MS_PWR, LOW);
  delay(USB_PWR_SW_PWR_DELAY);
  digitalWrite(USB_MS_PWR, HIGH);
  delay(USB_PWR_SW_DATA_DELAY);
  digitalWrite(USB_MS_SW, (side == USB_SIDE_KVM) ? HIGH : LOW);
  usb_ms_side = side;
  watchdog_feed();
}

/* Status LED */
void set_led_mode(uint8_t mode) {
  led_mode = mode;
  led_last_toggle = millis();
  led_blink_state = false;
  if (mode == LED_MODE_OFF) {
    digitalWrite(LED_PROG, LOW);
  } else if (mode == LED_MODE_ON) {
    digitalWrite(LED_PROG, HIGH);
  }
}

void service_led() {
  uint32_t interval;
  uint32_t now;
  if (led_mode != LED_MODE_SLOW && led_mode != LED_MODE_FAST) {
    return;
  }
  interval = (led_mode == LED_MODE_FAST) ? LED_FAST_INTERVAL : LED_SLOW_INTERVAL;
  now = millis();
  if (now - led_last_toggle >= interval) {
    led_blink_state = !led_blink_state;
    digitalWrite(LED_PROG, led_blink_state ? HIGH : LOW);
    led_last_toggle = now;
  }
}

/* ATX buttons */
void release_all_buttons() {
  pwr_btn_active = 0;
  rst_btn_active = 0;
  digitalWrite(ATX_PWR_BTN, LOW);
  digitalWrite(ATX_RST_BTN, LOW);
}

void service_buttons() {
  uint32_t now = millis();
  if (pwr_btn_active && (now - pwr_btn_start) >= pwr_btn_duration) {
    pwr_btn_active = 0;
    digitalWrite(ATX_PWR_BTN, LOW);
  }
  if (rst_btn_active && (now - rst_btn_start) >= rst_btn_duration) {
    rst_btn_active = 0;
    digitalWrite(ATX_RST_BTN, LOW);
  }
}

/* Host link, DTR is asserted while the host has the port open */
void service_host_link() {
  uint8_t connected = USBSerial() ? 1 : 0;
  if (host_connected && !connected) {
    //Host closed the port or died, return to a safe idle state
    release_all_buttons();
    set_led_mode(LED_MODE_SLOW);
    rx_state = RX_WAIT_SYNC;
  }
  host_connected = connected;
}

void setup() {
  //Remember why we started: 0 software, 1 power on, 2 watchdog, 3 reset pin
  reset_cause = (PCON & MASK_RST_FLAG) >> 4;

  pinMode(ATX_PWR_LED, INPUT);
  pinMode(ATX_HDD_LED, INPUT);
  pinMode(ATX_RST_BTN, OUTPUT);
  pinMode(ATX_PWR_BTN, OUTPUT);
  pinMode(USB_MS_PWR, OUTPUT);
  pinMode(USB_MS_SW, OUTPUT);
  pinMode(LED_PROG, OUTPUT);

  release_all_buttons();
  digitalWrite(USB_MS_PWR, LOW);
  digitalWrite(USB_MS_SW, LOW);

  //Short boot blink so a restart is visible on the board
  for (uint8_t i = 0; i < 5; i++) {
    digitalWrite(LED_PROG, HIGH);
    delay(100);
    digitalWrite(LED_PROG, LOW);
    delay(100);
  }

  //Power on default: USB mass storage on the KVM host side
  set_usb_side(USB_SIDE_KVM);
  set_led_mode(LED_MODE_SLOW);

  watchdog_enable();
}

void loop() {
  watchdog_feed();

  //Handle every pending byte, no delay in the loop
  while (USBSerial_available()) {
    parser_feed((uint8_t)USBSerial_read());
  }

  service_host_link();
#ifdef ENABLE_ATX_CTRL
  service_buttons();
#endif
  service_led();
}
