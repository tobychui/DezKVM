package kvmhid

import "errors"

// ChipInfo is the answer of the keyboard chip to GET_INFO.
type ChipInfo struct {
	Version       byte
	HostConnected bool // a computer uses the chip as keyboard and mouse
	NumLock       bool
	CapsLock      bool
	ScrollLock    bool
}

const cmdGetInfo = 0x01

// GetChipInfo asks the chip for its state. A chip without a computer on its
// USB port usually has no power and does not answer.
func (c *Controller) GetChipInfo() (ChipInfo, error) {
	cmd := []byte{0x57, 0xAB, 0x00, cmdGetInfo, 0x00, 0x00}
	cmd[5] = calcChecksum(cmd[:5])
	reply, err := c.transact(cmd, cmdGetInfo, hidReplyTimeout)
	if err != nil {
		return ChipInfo{}, err
	}
	if len(reply) < 3 {
		return ChipInfo{}, errors.New("short reply to GET_INFO")
	}
	return ChipInfo{
		Version:       reply[0],
		HostConnected: reply[1] != 0,
		NumLock:       reply[2]&0x01 != 0,
		CapsLock:      reply[2]&0x02 != 0,
		ScrollLock:    reply[2]&0x04 != 0,
	}, nil
}
