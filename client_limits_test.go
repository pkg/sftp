package sftp

import (
	"errors"
	"io"
	"net"
	"testing"

	sshfx "github.com/pkg/sftp/v2/encoding/ssh/filexfer"
	"github.com/pkg/sftp/v2/encoding/ssh/filexfer/openssh"
)

func writeTestPacket(w io.Writer, reqid uint32, pkt sshfx.Packet) error {
	header, payload, err := pkt.MarshalPacket(reqid, nil)
	if err != nil {
		return err
	}
	if _, err := w.Write(header); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err = w.Write(payload)
	}
	return err
}

func TestClientLimits(t *testing.T) {
	const (
		wantPacket = 34000
		wantRead   = 4096
		wantWrite  = 2048
		wantOpen   = 3
	)

	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})

	var maxReadReq, maxWriteReq uint32
	var limitsRequests int

	go func() {
		defer close(done)
		defer serverConn.Close()

		buf := make([]byte, sshfx.DefaultMaxPacketLength)
		var init sshfx.InitPacket
		if err := init.ReadSSHFXPFrom(serverConn, buf, sshfx.DefaultMaxPacketLength); err != nil {
			return
		}

		version := &sshfx.VersionPacket{
			Version:    sftpProtocolVersion,
			Extensions: []*sshfx.ExtensionPair{openssh.ExtensionLimits()},
		}
		data, err := version.MarshalBinary()
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := serverConn.Write(data); err != nil {
			return
		}

		// net.Pipe is unbuffered, and the client sends requests concurrently,
		// so replies must not block reading the next request.
		type reply struct {
			reqid uint32
			pkt   sshfx.Packet
		}
		replies := make(chan reply, 64)
		defer close(replies)

		go func() {
			for r := range replies {
				if err := writeTestPacket(serverConn, r.reqid, r.pkt); err != nil {
					serverConn.Close() // unblocks the reader; keep draining replies.
				}
			}
		}()

		for {
			var req sshfx.RequestPacket
			if err := req.ReadSSHFXPFrom(serverConn, buf, sshfx.DefaultMaxPacketLength); err != nil {
				return
			}

			var resp sshfx.Packet
			switch p := req.Request.(type) {
			case *sshfx.ExtendedPacket:
				name := p.ExtendedRequest
				if name != "limits@openssh.com" {
					t.Errorf("extended request = %q, want limits@openssh.com", name)
				}
				limitsRequests++
				resp = &openssh.LimitsExtendedReplyPacket{
					MaxPacketLength: wantPacket,
					MaxReadLength:   wantRead,
					MaxWriteLength:  wantWrite,
					MaxOpenHandles:  wantOpen,
				}

			case *sshfx.OpenPacket:
				resp = &sshfx.HandlePacket{Handle: "somehandle"}

			case *sshfx.ReadPacket:
				if p.Length > maxReadReq {
					maxReadReq = p.Length
				}
				resp = &sshfx.DataPacket{Data: make([]byte, p.Length)}

			case *sshfx.WritePacket:
				if n := uint32(len(p.Data)); n > maxWriteReq {
					maxWriteReq = n
				}
				resp = &sshfx.StatusPacket{StatusCode: sshfx.StatusOK}

			case *sshfx.ClosePacket:
				resp = &sshfx.StatusPacket{StatusCode: sshfx.StatusOK}

			default:
				t.Errorf("unexpected request %T", req.Request)
				resp = &sshfx.StatusPacket{StatusCode: sshfx.StatusOpUnsupported}
			}

			replies <- reply{req.RequestID, resp}
		}
	}()

	cl, err := NewClientPipe(t.Context(), clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		cl.Close()
		<-done
	}()

	if limitsRequests != 1 {
		t.Errorf("limits requests = %d, want 1", limitsRequests)
	}

	got, err := cl.Limits()
	if err != nil {
		t.Fatalf("Limits() error = %v", err)
	}
	want := openssh.LimitsExtendedReplyPacket{
		MaxPacketLength: wantPacket,
		MaxReadLength:   wantRead,
		MaxWriteLength:  wantWrite,
		MaxOpenHandles:  wantOpen,
	}
	if *got != want {
		t.Errorf("Limits() = %+v, want %+v", *got, want)
	}

	f, err := cl.Open("somefile")
	if err != nil {
		t.Fatal(err)
	}

	const dataLen = 5000
	if n, err := f.Write(make([]byte, dataLen)); err != nil || n != dataLen {
		t.Fatalf("Write() = (%d, %v), want (%d, nil)", n, err, dataLen)
	}
	if maxWriteReq == 0 || maxWriteReq > wantWrite {
		t.Errorf("largest write request = %d, want 1..%d", maxWriteReq, wantWrite)
	}

	if n, err := f.ReadAt(make([]byte, dataLen), 0); err != nil || n != dataLen {
		t.Fatalf("ReadAt() = (%d, %v), want (%d, nil)", n, err, dataLen)
	}
	if maxReadReq == 0 || maxReadReq > wantRead {
		t.Errorf("largest read request = %d, want 1..%d", maxReadReq, wantRead)
	}

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestClientLimitsPacketLengthCapsRequestSize(t *testing.T) {
	cl := &Client{maxDataLen: sshfx.DefaultMaxDataLength}
	cl.applyLimits(&openssh.LimitsExtendedReplyPacket{MaxPacketLength: 2000})

	want := 2000 - sshfx.MaxPacketLengthOverhead
	if got := cl.readDataLen(); got != want {
		t.Errorf("readDataLen() = %d, want %d", got, want)
	}
	if got := cl.writeDataLen(); got != want {
		t.Errorf("writeDataLen() = %d, want %d", got, want)
	}
}

func TestClientLimitsNotAdvertised(t *testing.T) {
	cl := &Client{}
	if _, err := cl.Limits(); !errors.Is(err, sshfx.StatusOpUnsupported) {
		t.Fatalf("Limits() error = %v, want %v", err, sshfx.StatusOpUnsupported)
	}
}
