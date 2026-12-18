package hub

import (
	"encoding/hex"
	"fmt"
	"net"
	"strings"
)

const (
	macRepetitions       = 16
	defaultBroadcastAddr = "255.255.255.255"
	defaultWakeOnLANPort = 9
)

// BuildMagicPacket accepts a MAC address that's colon- or hyphen-separated,
// in either case.
func BuildMagicPacket(macAddress string) ([]byte, error) {
	cleaned := strings.NewReplacer(":", "", "-", "").Replace(macAddress)
	macBytes, err := hex.DecodeString(cleaned)
	if err != nil || len(macBytes) != 6 {
		return nil, fmt.Errorf("invalid MAC address: %q", macAddress)
	}

	// WoL magic packet: 6 bytes of 0xFF, then the MAC repeated 16 times.
	packet := make([]byte, 0, 6+6*macRepetitions)
	for i := 0; i < 6; i++ {
		packet = append(packet, 0xff)
	}
	for i := 0; i < macRepetitions; i++ {
		packet = append(packet, macBytes...)
	}
	return packet, nil
}

// WakeOnLanSender broadcasts a WoL magic packet over UDP on the local L2 segment.
type WakeOnLanSender struct {
	broadcastAddress string
	port             int
}

// NewWakeOnLanSender returns a sender broadcasting to the default
// 255.255.255.255:9.
func NewWakeOnLanSender() *WakeOnLanSender {
	return &WakeOnLanSender{broadcastAddress: defaultBroadcastAddr, port: defaultWakeOnLANPort}
}

func (s *WakeOnLanSender) Send(macAddress string) error {
	packet, err := BuildMagicPacket(macAddress)
	if err != nil {
		return err
	}

	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return err
	}
	defer conn.Close()
	// No SO_BROADCAST here: Go's net sets it on every UDP socket.

	dest, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("%s:%d", s.broadcastAddress, s.port))
	if err != nil {
		return err
	}
	_, err = conn.WriteTo(packet, dest)
	return err
}
