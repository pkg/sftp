package sftp

import (
	"encoding"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type _testSender struct {
	sent chan encoding.BinaryMarshaler
}

func newTestSender() *_testSender {
	return &_testSender{make(chan encoding.BinaryMarshaler)}
}

func (s _testSender) sendPacket(p encoding.BinaryMarshaler) error {
	s.sent <- p
	return nil
}

type fakepacket struct {
	reqid uint32
	oid   uint32
}

func fake(rid, order uint32) fakepacket {
	return fakepacket{reqid: rid, oid: order}
}

func (fakepacket) MarshalBinary() ([]byte, error) {
	return make([]byte, 4), nil
}

func (fakepacket) UnmarshalBinary([]byte) error {
	return nil
}

func (f fakepacket) id() uint32 {
	return f.reqid
}

type pair struct {
	in, out fakepacket
}

type orderedPair struct {
	in  orderedRequest
	out orderedResponse
}

// basic test
var ttable1 = []pair{
	{fake(0, 0), fake(0, 0)},
	{fake(1, 1), fake(1, 1)},
	{fake(2, 2), fake(2, 2)},
	{fake(3, 3), fake(3, 3)},
}

// outgoing packets out of order
var ttable2 = []pair{
	{fake(10, 0), fake(12, 2)},
	{fake(11, 1), fake(11, 1)},
	{fake(12, 2), fake(13, 3)},
	{fake(13, 3), fake(10, 0)},
}

// request ids are not incremental
var ttable3 = []pair{
	{fake(7, 0), fake(7, 0)},
	{fake(1, 1), fake(1, 1)},
	{fake(9, 2), fake(3, 3)},
	{fake(3, 3), fake(9, 2)},
}

// request ids are all the same
var ttable4 = []pair{
	{fake(1, 0), fake(1, 0)},
	{fake(1, 1), fake(1, 1)},
	{fake(1, 2), fake(1, 3)},
	{fake(1, 3), fake(1, 2)},
}

var tables = [][]pair{ttable1, ttable2, ttable3, ttable4}

func TestPacketManager(t *testing.T) {
	sender := newTestSender()
	s := newPktMgr(sender)

	for i := range tables {
		table := tables[i]
		orderedPairs := make([]orderedPair, 0, len(table))
		for _, p := range table {
			orderedPairs = append(orderedPairs, orderedPair{
				in:  orderedRequest{p.in, p.in.oid},
				out: orderedResponse{p.out, p.out.oid},
			})
		}
		for _, p := range orderedPairs {
			s.incomingPacket(p.in)
		}
		for _, p := range orderedPairs {
			s.readyPacket(p.out)
		}
		for _, p := range table {
			pkt := <-sender.sent
			id := pkt.(orderedResponse).id()
			assert.Equal(t, id, p.in.id())
		}
	}
	s.close()
}

func TestTransferConflicts(t *testing.T) {
	read := func(handle string, offset uint64, length uint32) transfer {
		tr, ok := newTransfer(orderedRequest{requestPacket: &sshFxpReadPacket{Handle: handle, Offset: offset, Len: length}})
		assert.True(t, ok)
		return tr
	}
	write := func(handle string, offset uint64, length uint32) transfer {
		tr, ok := newTransfer(orderedRequest{requestPacket: &sshFxpWritePacket{Handle: handle, Offset: offset, Length: length}})
		assert.True(t, ok)
		return tr
	}
	_, ok := newTransfer(orderedRequest{requestPacket: &sshFxpFstatPacket{Handle: "1"}})
	assert.False(t, ok)

	testCases := []struct {
		name     string
		a, b     transfer
		conflict bool
	}{
		{"overlapping writes", write("1", 0, 10), write("1", 9, 10), true},
		{"adjacent writes", write("1", 0, 10), write("1", 10, 10), false},
		{"write inside a write", write("1", 0, 10), write("1", 2, 3), true},
		{"overlapping read and write", read("1", 5, 10), write("1", 0, 10), true},
		{"adjacent read and write", read("1", 10, 10), write("1", 0, 10), false},
		{"overlapping reads", read("1", 0, 10), read("1", 0, 10), false},
		{"overlapping writes on two handles", write("1", 0, 10), write("2", 0, 10), false},
		{"write up to the largest offset", write("1", math.MaxUint64-5, 10), write("1", math.MaxUint64-1, 1), true},
		{"write before one up to the largest offset", write("1", math.MaxUint64-5, 10), write("1", 0, 10), false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.conflict, tc.a.conflictsWith(tc.b))
			assert.Equal(t, tc.conflict, tc.b.conflictsWith(tc.a))
		})
	}
}

type discardSender struct{}

func (discardSender) sendPacket(encoding.BinaryMarshaler) error { return nil }

// heldWorkers runs workerChan with workers that hold every request they start
// until the test finishes it.
type heldWorkers struct {
	t       *testing.T
	s       *packetManager
	pktChan chan orderedRequest
	started chan uint32
	mu      sync.Mutex
	gates   map[uint32]chan struct{}
	closed  bool
}

func newHeldWorkers(t *testing.T) *heldWorkers {
	h := &heldWorkers{
		t:       t,
		s:       newPktMgr(discardSender{}),
		started: make(chan uint32, 64),
		gates:   make(map[uint32]chan struct{}),
	}
	var wg sync.WaitGroup
	h.pktChan = h.s.workerChan(func(ch chan orderedRequest) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for pkt := range ch {
				h.started <- pkt.id()
				<-h.gate(pkt.id())
				h.s.readyPacket(h.s.newOrderedResponse(&sshFxpStatusPacket{ID: pkt.id()}, pkt.orderID()))
			}
		}()
	})
	t.Cleanup(func() {
		h.mu.Lock()
		h.closed = true
		for id := range h.gates {
			h.release(id)
		}
		h.mu.Unlock()
		close(h.pktChan)
		wg.Wait()
		<-h.s.fini
	})
	return h
}

// gate returns the channel closed when the request is finished.
func (h *heldWorkers) gate(id uint32) chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, ok := h.gates[id]; !ok {
		h.gates[id] = make(chan struct{})
		if h.closed {
			h.release(id)
		}
	}
	return h.gates[id]
}

func (h *heldWorkers) release(id uint32) {
	select {
	case <-h.gates[id]:
	default:
		close(h.gates[id])
	}
}

func (h *heldWorkers) send(pkts ...requestPacket) {
	for _, pkt := range pkts {
		h.pktChan <- h.s.newOrderedRequest(pkt)
	}
}

func (h *heldWorkers) finish(ids ...uint32) {
	for _, id := range ids {
		c := h.gate(id)
		h.mu.Lock()
		h.release(id)
		h.mu.Unlock()
		<-c
	}
}

// expectStarted checks that the workers start these requests and no other.
func (h *heldWorkers) expectStarted(ids ...uint32) {
	h.t.Helper()
	missing := make(map[uint32]bool)
	for _, id := range ids {
		missing[id] = true
	}
	for len(missing) > 0 {
		select {
		case id := <-h.started:
			if !missing[id] {
				h.t.Fatalf("request %d started before the requests it has to wait for are answered", id)
			}
			delete(missing, id)
		case <-time.After(5 * time.Second):
			h.t.Fatalf("requests not started: %v", missing)
		}
	}
	select {
	case id := <-h.started:
		h.t.Fatalf("request %d started before the requests it has to wait for are answered", id)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestWorkerChanRequestOrder(t *testing.T) {
	read := func(id uint32, handle string, offset uint64) requestPacket {
		return &sshFxpReadPacket{ID: id, Handle: handle, Offset: offset, Len: 10}
	}
	write := func(id uint32, handle string, offset uint64) requestPacket {
		return &sshFxpWritePacket{ID: id, Handle: handle, Offset: offset, Length: 10}
	}
	type step struct {
		send    []requestPacket
		started []uint32
		finish  []uint32
	}
	testCases := []struct {
		name  string
		steps []step
	}{
		{"transfers on different ranges run together", []step{
			{[]requestPacket{write(1, "1", 0), write(2, "1", 10), read(3, "1", 20), read(4, "1", 25)},
				[]uint32{1, 2, 3, 4}, []uint32{1, 2, 3, 4}},
		}},
		{"transfers on different handles run together", []step{
			{[]requestPacket{write(1, "1", 0), write(2, "2", 0), read(3, "3", 0)}, []uint32{1, 2, 3}, []uint32{1, 2, 3}},
		}},
		{"overlapping reads run together", []step{
			{[]requestPacket{read(1, "1", 0), read(2, "1", 0)}, []uint32{1, 2}, []uint32{1, 2}},
		}},
		{"overlapping writes run in order", []step{
			{[]requestPacket{write(1, "1", 0), write(2, "1", 5)}, []uint32{1}, []uint32{1}},
			{nil, []uint32{2}, []uint32{2}},
		}},
		{"a read waits for an overlapping write", []step{
			{[]requestPacket{write(1, "1", 0), read(2, "1", 5)}, []uint32{1}, []uint32{1}},
			{nil, []uint32{2}, []uint32{2}},
		}},
		{"a write waits for an overlapping read", []step{
			{[]requestPacket{read(1, "1", 0), write(2, "1", 5)}, []uint32{1}, []uint32{1}},
			{nil, []uint32{2}, []uint32{2}},
		}},
		{"another request waits for the transfers", []step{
			{[]requestPacket{write(1, "1", 0), read(2, "2", 0), &sshFxpFstatPacket{ID: 3, Handle: "1"}},
				[]uint32{1, 2}, []uint32{1}},
			{nil, nil, []uint32{2}},
			{nil, []uint32{3}, []uint32{3}},
		}},
		{"transfers wait for another request", []step{
			{[]requestPacket{&sshFxpFsetstatPacket{ID: 1, Handle: "1"}, write(2, "1", 0), read(3, "2", 0)},
				[]uint32{1}, []uint32{1}},
			{nil, []uint32{2, 3}, []uint32{2, 3}},
		}},
		{"a close waits for the transfers and they wait for it", []step{
			{[]requestPacket{read(1, "1", 0), &sshFxpClosePacket{ID: 2, Handle: "1"}, read(3, "1", 0)},
				[]uint32{1}, []uint32{1}},
			{nil, []uint32{2}, []uint32{2}},
			{nil, []uint32{3}, []uint32{3}},
		}},
		{"other requests run one at a time", []step{
			{[]requestPacket{&sshFxpStatPacket{ID: 1, Path: "/a"}, &sshFxpStatPacket{ID: 2, Path: "/a"}},
				[]uint32{1}, []uint32{1}},
			{nil, []uint32{2}, []uint32{2}},
		}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHeldWorkers(t)
			for _, s := range tc.steps {
				h.send(s.send...)
				h.expectStarted(s.started...)
				h.finish(s.finish...)
			}
		})
	}
}

func (p sshFxpRemovePacket) String() string {
	return fmt.Sprintf("RmPkt:%d", p.ID)
}
func (p sshFxpOpenPacket) String() string {
	return fmt.Sprintf("OpPkt:%d", p.ID)
}
func (p sshFxpWritePacket) String() string {
	return fmt.Sprintf("WrPkt:%d", p.ID)
}
func (p sshFxpClosePacket) String() string {
	return fmt.Sprintf("ClPkt:%d", p.ID)
}
