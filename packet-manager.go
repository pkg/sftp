package sftp

import (
	"encoding"
	"math"
	"slices"
	"sort"
	"sync"
)

// The goal of the packetManager is to keep the outgoing packets in the same
// order as the incoming as is requires by section 7 of the RFC.

type packetManager struct {
	requests    chan orderedPacket
	responses   chan orderedPacket
	fini        chan struct{}
	incoming    orderedPackets
	outgoing    orderedPackets
	sender      packetSender // connection object
	working     *sync.WaitGroup
	packetCount uint32
	// it is not nil if the allocator is enabled
	alloc *allocator
	// reads and writes handed to the workers and not answered yet
	transfersMu sync.Mutex
	transfers   []transfer
}

// transfer is the byte range a READ or a WRITE works on.
type transfer struct {
	orderID uint32
	handle  string
	start   uint64
	end     uint64
	write   bool
}

// newTransfer returns the range of pkt, false if it is not a READ or a WRITE.
func newTransfer(pkt orderedRequest) (transfer, bool) {
	t := transfer{orderID: pkt.orderID()}
	var length uint32
	switch p := pkt.requestPacket.(type) {
	case *sshFxpReadPacket:
		t.handle, t.start, length = p.Handle, p.Offset, p.Len
	case *sshFxpWritePacket:
		t.handle, t.start, length, t.write = p.Handle, p.Offset, p.Length, true
	default:
		return t, false
	}
	t.end = t.start + uint64(length)
	// Defensive: the sum overflows only for an offset no file can reach.
	if t.end < t.start {
		t.end = math.MaxUint64
	}
	return t, true
}

func (t transfer) conflictsWith(o transfer) bool {
	return t.start < o.end && o.start < t.end && (t.write || o.write) && t.handle == o.handle
}

type packetSender interface {
	sendPacket(encoding.BinaryMarshaler) error
}

func newPktMgr(sender packetSender) *packetManager {
	s := &packetManager{
		requests:  make(chan orderedPacket, SftpServerWorkerCount),
		responses: make(chan orderedPacket, SftpServerWorkerCount),
		fini:      make(chan struct{}),
		incoming:  make([]orderedPacket, 0, SftpServerWorkerCount),
		outgoing:  make([]orderedPacket, 0, SftpServerWorkerCount),
		sender:    sender,
		working:   &sync.WaitGroup{},
	}
	go s.controller()
	return s
}

// // packet ordering
func (s *packetManager) newOrderID() uint32 {
	s.packetCount++
	return s.packetCount
}

// returns the next orderID without incrementing it.
// This is used before receiving a new packet, with the allocator enabled, to associate
// the slice allocated for the received packet with the orderID that will be used to mark
// the allocated slices for reuse once the request is served
func (s *packetManager) getNextOrderID() uint32 {
	return s.packetCount + 1
}

type orderedRequest struct {
	requestPacket
	orderid uint32
}

func (s *packetManager) newOrderedRequest(p requestPacket) orderedRequest {
	return orderedRequest{requestPacket: p, orderid: s.newOrderID()}
}
func (p orderedRequest) orderID() uint32 { return p.orderid }

type orderedResponse struct {
	responsePacket
	orderid uint32
}

func (s *packetManager) newOrderedResponse(p responsePacket, id uint32,
) orderedResponse {
	return orderedResponse{responsePacket: p, orderid: id}
}
func (p orderedResponse) orderID() uint32 { return p.orderid }

type orderedPacket interface {
	id() uint32
	orderID() uint32
}
type orderedPackets []orderedPacket

func (o orderedPackets) Sort() {
	sort.Slice(o, func(i, j int) bool {
		return o[i].orderID() < o[j].orderID()
	})
}

// // packet registry
// register incoming packets to be handled
func (s *packetManager) incomingPacket(pkt orderedRequest) {
	s.working.Add(1)
	s.requests <- pkt
}

// register outgoing packets as being ready
func (s *packetManager) readyPacket(pkt orderedResponse) {
	s.responses <- pkt
	s.removeTransfer(pkt.orderID())
	s.working.Done()
}

// conflicts reports whether t conflicts with a transfer handed to the workers
// and not answered yet.
func (s *packetManager) conflicts(t transfer) bool {
	s.transfersMu.Lock()
	defer s.transfersMu.Unlock()

	return slices.ContainsFunc(s.transfers, t.conflictsWith)
}

// addTransfer registers t as handed to the workers.
func (s *packetManager) addTransfer(t transfer) {
	s.transfersMu.Lock()
	defer s.transfersMu.Unlock()

	s.transfers = append(s.transfers, t)
}

// removeTransfer forgets the transfer with the given order id, if any.
func (s *packetManager) removeTransfer(orderID uint32) {
	s.transfersMu.Lock()
	defer s.transfersMu.Unlock()

	for i := range s.transfers {
		if s.transfers[i].orderID == orderID {
			last := len(s.transfers) - 1
			s.transfers[i] = s.transfers[last]
			s.transfers[last] = transfer{}
			s.transfers = s.transfers[:last]
			return
		}
	}
}

// shut down packetManager controller
func (s *packetManager) close() {
	// pause until current packets are processed
	s.working.Wait()
	close(s.fini)
}

// Passed a worker function, returns a channel for incoming packets.
// Keep process packet responses in the order they are received while
// maximizing throughput of file transfers.
func (s *packetManager) workerChan(runWorker func(chan orderedRequest),
) chan orderedRequest {
	// multiple workers for faster read/writes
	rwChan := make(chan orderedRequest, SftpServerWorkerCount)
	for i := 0; i < SftpServerWorkerCount; i++ {
		runWorker(rwChan)
	}

	// single worker to enforce sequential processing of everything else
	cmdChan := make(chan orderedRequest)
	runWorker(cmdChan)

	pktChan := make(chan orderedRequest, SftpServerWorkerCount)
	go func() {
		// transferring is true if the last request handed to the workers is a
		// READ or a WRITE.
		var transferring bool
		for pkt := range pktChan {
			t, isTransfer := newTransfer(pkt)
			// Reads and writes wait for any other request received before
			// them, and any other request waits for them: a FSTAT sees the
			// writes, a CLOSE does not run while they use the handle.
			// incomingPacket() call must occur after the waits.
			if isTransfer != transferring {
				s.working.Wait()
				transferring = isTransfer
			}
			if !isTransfer {
				s.incomingPacket(pkt)
				// all non-RW use sequential cmdChan
				cmdChan <- pkt
				continue
			}
			// Reads and writes run in parallel. The ones that overlap on the
			// same handle, unless both read, run in the order they are received.
			if s.conflicts(t) {
				s.working.Wait()
			}
			s.addTransfer(t)
			s.incomingPacket(pkt)
			rwChan <- pkt
		}
		close(rwChan)
		close(cmdChan)
		s.close()
	}()

	return pktChan
}

// process packets
func (s *packetManager) controller() {
	for {
		select {
		case pkt := <-s.requests:
			debug("incoming id (oid): %v (%v)", pkt.id(), pkt.orderID())
			s.incoming = append(s.incoming, pkt)
			s.incoming.Sort()
		case pkt := <-s.responses:
			debug("outgoing id (oid): %v (%v)", pkt.id(), pkt.orderID())
			s.outgoing = append(s.outgoing, pkt)
			s.outgoing.Sort()
		case <-s.fini:
			return
		}
		s.maybeSendPackets()
	}
}

// send as many packets as are ready
func (s *packetManager) maybeSendPackets() {
	for {
		if len(s.outgoing) == 0 || len(s.incoming) == 0 {
			debug("break! -- outgoing: %v; incoming: %v",
				len(s.outgoing), len(s.incoming))
			break
		}
		out := s.outgoing[0]
		in := s.incoming[0]
		// debug("incoming: %v", ids(s.incoming))
		// debug("outgoing: %v", ids(s.outgoing))
		if in.orderID() == out.orderID() {
			debug("Sending packet: %v", out.id())
			s.sender.sendPacket(out.(encoding.BinaryMarshaler))
			if s.alloc != nil {
				// mark for reuse the slices allocated for this request
				s.alloc.ReleasePages(in.orderID())
			}
			// pop off heads
			copy(s.incoming, s.incoming[1:])            // shift left
			s.incoming[len(s.incoming)-1] = nil         // clear last
			s.incoming = s.incoming[:len(s.incoming)-1] // remove last
			copy(s.outgoing, s.outgoing[1:])            // shift left
			s.outgoing[len(s.outgoing)-1] = nil         // clear last
			s.outgoing = s.outgoing[:len(s.outgoing)-1] // remove last
		} else {
			break
		}
	}
}

// func oids(o []orderedPacket) []uint32 {
// 	res := make([]uint32, 0, len(o))
// 	for _, v := range o {
// 		res = append(res, v.orderId())
// 	}
// 	return res
// }
// func ids(o []orderedPacket) []uint32 {
// 	res := make([]uint32, 0, len(o))
// 	for _, v := range o {
// 		res = append(res, v.id())
// 	}
// 	return res
// }
