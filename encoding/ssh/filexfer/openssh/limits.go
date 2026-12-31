package openssh

import (
	sshfx "github.com/pkg/sftp/v2/encoding/ssh/filexfer"
)

const extensionLimits = "limits@openssh.com"

// ExtensionLimits returns an ExtensionPair suitable to append into an sshfx.InitPacket or sshfx.VersionPacket.
func ExtensionLimits() *sshfx.ExtensionPair {
	return &sshfx.ExtensionPair{
		Name: extensionLimits,
		Data: "1",
	}
}

// LimitsExtendedPacket defines the limits@openssh.com extended packet.
type LimitsExtendedPacket struct{}

// Type returns the SSH_FXP_EXTENDED packet type.
func (ep *LimitsExtendedPacket) Type() sshfx.PacketType {
	return sshfx.PacketTypeExtended
}

// MarshalSize returns the number of bytes that the extended request data would marshal into.
func (ep *LimitsExtendedPacket) MarshalSize() int {
	return 0
}

// ExtendedRequest returns the SSH_FXP_EXTENDED extended-request field associated with this packet type.
func (ep *LimitsExtendedPacket) ExtendedRequest() string {
	return extensionLimits
}

// MarshalPacket returns ep as a two-part binary encoding of the full extended packet.
func (ep *LimitsExtendedPacket) MarshalPacket(reqid uint32, b []byte) (header, payload []byte, err error) {
	p := &sshfx.ExtendedPacket{
		ExtendedRequest: extensionLimits,

		Data: ep,
	}
	return p.MarshalPacket(reqid, b)
}

// MarshalInto encodes ep into the binary encoding of the limits@openssh.com extended packet-specific data.
func (ep *LimitsExtendedPacket) MarshalInto(buf *sshfx.Buffer) {}

// MarshalBinary encodes ep into the binary encoding of the limits@openssh.com extended packet-specific data.
//
// NOTE: This _only_ encodes the packet-specific data, it does not encode the full extended packet.
func (ep *LimitsExtendedPacket) MarshalBinary() ([]byte, error) {
	return nil, nil
}

// UnmarshalFrom decodes the limits@openssh.com extended packet-specific data from buf.
func (ep *LimitsExtendedPacket) UnmarshalFrom(buf *sshfx.Buffer) (err error) {
	*ep = LimitsExtendedPacket{}
	return buf.Err
}

// UnmarshalBinary decodes the limits@openssh.com extended packet-specific data into ep.
func (ep *LimitsExtendedPacket) UnmarshalBinary(data []byte) (err error) {
	return ep.UnmarshalFrom(sshfx.NewBuffer(data))
}

// LimitsExtendedReplyPacket defines the extended reply packet for a limits@openssh.com request.
type LimitsExtendedReplyPacket struct {
	MaxPacketLength uint64 /* total size of a single SFTP packet */
	MaxReadLength   uint64 /* largest length in an SSH_FXP_READ request */
	MaxWriteLength  uint64 /* largest length in an SSH_FXP_WRITE request */
	MaxOpenHandles  uint64 /* maximum number of active handles */
}

// Type returns the SSH_FXP_EXTENDED_REPLY packet type.
func (ep *LimitsExtendedReplyPacket) Type() sshfx.PacketType {
	return sshfx.PacketTypeExtendedReply
}

// MarshalSize returns the number of bytes that the extended request data would marshal into.
func (ep *LimitsExtendedReplyPacket) MarshalSize() int {
	// 4 times uint64(fields)
	return 4 * 8
}

// MarshalPacket returns ep as a two-part binary encoding of the full extended reply packet.
func (ep *LimitsExtendedReplyPacket) MarshalPacket(reqid uint32, b []byte) (header, payload []byte, err error) {
	p := &sshfx.ExtendedReplyPacket{
		Data: ep,
	}
	return p.MarshalPacket(reqid, b)
}

// UnmarshalPacketBody returns ep as a two-part binary encoding of the full extended reply packet.
func (ep *LimitsExtendedReplyPacket) UnmarshalPacketBody(buf *sshfx.Buffer) (err error) {
	p := &sshfx.ExtendedReplyPacket{
		Data: ep,
	}
	return p.UnmarshalPacketBody(buf)
}

// MarshalInto encodes ep into the binary encoding of the limits@openssh.com extended reply packet-specific data.
func (ep *LimitsExtendedReplyPacket) MarshalInto(buf *sshfx.Buffer) {
	buf.AppendUint64(ep.MaxPacketLength)
	buf.AppendUint64(ep.MaxReadLength)
	buf.AppendUint64(ep.MaxWriteLength)
	buf.AppendUint64(ep.MaxOpenHandles)
}

// MarshalBinary encodes ep into the binary encoding of the limits@openssh.com extended reply packet-specific data.
//
// NOTE: This _only_ encodes the packet-specific data, it does not encode the full extended reply packet.
func (ep *LimitsExtendedReplyPacket) MarshalBinary() ([]byte, error) {
	buf := sshfx.NewMarshalBuffer(ep.MarshalSize())
	ep.MarshalInto(buf)
	return buf.Bytes(), nil
}

// UnmarshalFrom decodes the limits@openssh.com extended reply packet-specific data into ep.
func (ep *LimitsExtendedReplyPacket) UnmarshalFrom(buf *sshfx.Buffer) (err error) {
	*ep = LimitsExtendedReplyPacket{
		MaxPacketLength: buf.ConsumeUint64(),
		MaxReadLength:   buf.ConsumeUint64(),
		MaxWriteLength:  buf.ConsumeUint64(),
		MaxOpenHandles:  buf.ConsumeUint64(),
	}

	return buf.Err
}

// UnmarshalBinary decodes the limits@openssh.com extended reply packet-specific data into ep.
func (ep *LimitsExtendedReplyPacket) UnmarshalBinary(data []byte) (err error) {
	return ep.UnmarshalFrom(sshfx.NewBuffer(data))
}
