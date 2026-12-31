package openssh

import (
	"bytes"
	"testing"

	sshfx "github.com/pkg/sftp/v2/encoding/ssh/filexfer"
)

var _ sshfx.PacketMarshaller = &LimitsExtendedPacket{}

func init() {
	sshfx.RegisterExtendedPacketType[LimitsExtendedPacket]()
}

func TestLimitsExtendedPacket(t *testing.T) {
	const id = 42

	ep := &LimitsExtendedPacket{}

	data, err := sshfx.ComposePacket(ep.MarshalPacket(id, nil))
	if err != nil {
		t.Fatal("unexpected error:", err)
	}

	want := []byte{
		0x00, 0x00, 0x00, 27,
		200,
		0x00, 0x00, 0x00, 42,
		0x00, 0x00, 0x00, 18, 'l', 'i', 'm', 'i', 't', 's', '@', 'o', 'p', 'e', 'n', 's', 's', 'h', '.', 'c', 'o', 'm',
	}

	if !bytes.Equal(data, want) {
		t.Fatalf("MarshalPacket() = %X, but wanted %X", data, want)
	}

	var p sshfx.ExtendedPacket

	// UnmarshalPacketBody assumes the (length, type, request-id) have already been consumed.
	if err := p.UnmarshalPacketBody(sshfx.NewBuffer(data[9:])); err != nil {
		t.Fatal("unexpected error:", err)
	}

	if p.ExtendedRequest != extensionLimits {
		t.Errorf("UnmarshalPacketBody(): ExtendedRequest was %q, but expected %q", p.ExtendedRequest, extensionLimits)
	}

	if _, ok := p.Data.(*LimitsExtendedPacket); !ok {
		t.Fatalf("UnmarshaledPacketBody(): Data was type %T, but expected *LimitsExtendedPacket", p.Data)
	}
}

var _ sshfx.Packet = &LimitsExtendedReplyPacket{}

func TestLimitsExtendedReplyPacket(t *testing.T) {
	ep := &LimitsExtendedReplyPacket{
		MaxPacketLength: 34000,
		MaxReadLength:   32768,
		MaxWriteLength:  16384,
		MaxOpenHandles:  100,
	}

	data, err := sshfx.ComposePacket(ep.MarshalPacket(42, nil))
	if err != nil {
		t.Fatal("unexpected error:", err)
	}

	want := []byte{
		0x00, 0x00, 0x00, 37,
		201,
		0x00, 0x00, 0x00, 42,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x84, 0xd0,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x40, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x64,
	}

	if !bytes.Equal(data, want) {
		t.Fatalf("MarshalPacket() = %X, but wanted %X", data, want)
	}

	var raw sshfx.RawPacket
	if err := raw.UnmarshalBinary(data[4:]); err != nil {
		t.Fatal("unexpected error:", err)
	}

	var got LimitsExtendedReplyPacket
	if err := got.UnmarshalPacketBody(&raw.Data); err != nil {
		t.Fatal("unexpected error:", err)
	}

	if got != *ep {
		t.Errorf("UnmarshalPacketBody() = %+v, but expected %+v", got, *ep)
	}
}
