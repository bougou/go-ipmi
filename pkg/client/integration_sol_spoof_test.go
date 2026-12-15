package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bougou/go-ipmi/pkg/bmc"
	"github.com/bougou/go-ipmi/pkg/clock"
	"github.com/bougou/go-ipmi/pkg/hal/mock"
	"github.com/bougou/go-ipmi/pkg/protocol"
	"github.com/bougou/go-ipmi/pkg/server"
	"github.com/bougou/go-ipmi/pkg/transport/udp"
	"github.com/bougou/go-ipmi/pkg/types"
)

// peerPacketConn records the client's address so a test can send forged
// datagrams to it from the BMC's own address, as an attacker spoofing the
// BMC's source address would.
type peerPacketConn struct {
	*udp.Conn
	mu   sync.Mutex
	peer net.Addr
	// intercept, if set, sees each client datagram; returning true
	// drops it before the server does.
	intercept func(pkt []byte) bool
}

func (p *peerPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, addr, err := p.Conn.ReadFrom(b)
		if err != nil {
			return n, addr, err
		}
		p.mu.Lock()
		p.peer = addr
		intercept := p.intercept
		p.mu.Unlock()
		if intercept == nil || !intercept(b[:n]) {
			return n, addr, nil
		}
	}
}

func (p *peerPacketConn) setIntercept(fn func(pkt []byte) bool) {
	p.mu.Lock()
	p.intercept = fn
	p.mu.Unlock()
}

func (p *peerPacketConn) inject(t *testing.T, pkt []byte) {
	t.Helper()
	p.mu.Lock()
	peer := p.peer
	p.mu.Unlock()
	if _, err := p.Conn.WriteTo(pkt, peer); err != nil {
		t.Fatalf("inject: %v", err)
	}
}

// TestSOLRejectsSpoofedPackets checks the client accepts only BMC packets
// that carry the protection the session negotiated: forged console output
// must never reach the SOL stream, while genuine output still does.
func TestSOLRejectsSpoofedPackets(t *testing.T) {
	// Longer than the genuine output, so a forgery reusing its sequence
	// number appends instead of being rejected as a shortened retry.
	const forged = "FORGED CONSOLE OUTPUT"
	sol := func(seq byte, data string) []byte {
		return (&types.SOLPayloadPacket{SequenceNumber: seq, CharacterData: []byte(data)}).Pack()
	}
	auth := types.PayloadFlagAuthenticated
	enc := types.PayloadFlagEncrypted
	for _, tt := range []struct {
		suite types.CipherSuiteID
		// forged builds a packet for the client's session ID, which an
		// observer of the cleartext session header knows, and each SOL
		// sequence number; sending all 15 defeats retransmission suppression.
		forged map[string]func(id uint32, seq byte) []byte
	}{
		{suite: types.CipherSuiteID1, forged: map[string]func(id uint32, seq byte) []byte{
			"wrong session ID": func(id uint32, seq byte) []byte {
				return protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), 0, id+1, uint32(seq), sol(seq, forged))
			},
			"session zero": func(id uint32, seq byte) []byte {
				return protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), 0, 0, 0, sol(seq, forged))
			},
		}},
		{suite: types.CipherSuiteID2, forged: map[string]func(id uint32, seq byte) []byte{
			"unauthenticated": func(id uint32, seq byte) []byte {
				return protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), 0, id, uint32(seq), sol(seq, forged))
			},
			"bad AuthCode": func(id uint32, seq byte) []byte {
				return append(protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), auth, id, uint32(seq), sol(seq, forged)),
					0xff, 0xff, 0x02, 0x07, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
			},
			"truncated AuthCode": func(id uint32, seq byte) []byte {
				return append(protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), auth, id, uint32(seq), sol(seq, forged)), 1)
			},
		}},
		{suite: types.CipherSuiteID17, forged: map[string]func(id uint32, seq byte) []byte{
			"plaintext": func(id uint32, seq byte) []byte {
				return protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), 0, id, uint32(seq), sol(seq, forged))
			},
			"claims encrypted only": func(id uint32, seq byte) []byte {
				return protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), enc, id, uint32(seq), make([]byte, 32))
			},
			"bad AuthCode": func(id uint32, seq byte) []byte {
				return append(protocol.BuildRMCPPlusPacket(uint8(types.PayloadTypeSOL), enc|auth, id, uint32(seq), make([]byte, 32)),
					0xff, 0xff, 0x02, 0x07, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16)
			},
		}},
	} {
		for name, forge := range tt.forged {
			t.Run(fmt.Sprintf("suite %d/%s", tt.suite, name), func(t *testing.T) {
				c, pc, fake := newSpoofTestServer(t, tt.suite)
				id := c.session.v20.consoleSessionID
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				inR, inW := io.Pipe()
				defer inW.Close()
				out := &lockedBuffer{}
				done := make(chan error, 1)
				go func() { done <- c.SOLActivate(ctx, inR, out, nil) }()

				fake.FeedRX([]byte("before "))
				waitForCondition(t, "genuine output", func() bool { return strings.Contains(out.String(), "before ") })
				for seq := byte(1); seq <= 15; seq++ {
					pc.inject(t, forge(id, seq))
				}
				fake.FeedRX([]byte("after"))
				waitForCondition(t, "output after forgeries", func() bool {
					select {
					case err := <-done:
						t.Fatalf("SOL session ended: %v, output %q", err, out.String())
					default:
					}
					got := out.String()
					return strings.Contains(got, "after") || strings.Contains(got, "FORGED")
				})
				// SOLActivate prints an activation banner first.
				if got := out.String(); strings.Contains(got, "FORGED") || !strings.HasSuffix(got, "\nbefore after") {
					t.Fatalf("console output = %q, want banner then %q", got, "before after")
				}
			})
		}
	}
}

// TestCommandRejectsSpoofedResponses checks forged IPMI command responses
// are rejected like forged SOL packets. The first Get Chassis Status request
// is withheld from the BMC, as if an attacker won the race to answer it, and
// a forged "power on" response is sent for every possible rqSeq, since the
// request may be encrypted. The client must ignore them and take the BMC's
// answer to its retry: power off.
func TestCommandRejectsSpoofedResponses(t *testing.T) {
	ipmi := uint8(types.PayloadTypeIPMI)
	auth := types.PayloadFlagAuthenticated
	for _, tt := range []struct {
		suite types.CipherSuiteID
		name  string
		forge func(id uint32, payload []byte) []byte
	}{
		{types.CipherSuiteID1, "wrong session ID", func(id uint32, p []byte) []byte {
			return protocol.BuildRMCPPlusPacket(ipmi, 0, id+1, 1, p)
		}},
		{types.CipherSuiteID1, "session zero", func(id uint32, p []byte) []byte {
			return protocol.BuildRMCPPlusPacket(ipmi, 0, 0, 0, p)
		}},
		{types.CipherSuiteID2, "unauthenticated", func(id uint32, p []byte) []byte {
			return protocol.BuildRMCPPlusPacket(ipmi, 0, id, 1, p)
		}},
		{types.CipherSuiteID2, "bad AuthCode", func(id uint32, p []byte) []byte {
			pkt := protocol.BuildRMCPPlusPacket(ipmi, auth, id, 1, p)
			pad := types.IntegrityPadLen(12, len(p))
			pkt = append(pkt, bytes.Repeat([]byte{0xff}, pad)...)
			return append(pkt, byte(pad), 0x07, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
		}},
		{types.CipherSuiteID17, "plaintext", func(id uint32, p []byte) []byte {
			return protocol.BuildRMCPPlusPacket(ipmi, 0, id, 1, p)
		}},
	} {
		t.Run(fmt.Sprintf("suite %d/%s", tt.suite, tt.name), func(t *testing.T) {
			c, pc, _ := newSpoofTestServer(t, tt.suite)
			c.WithTimeout(500 * time.Millisecond).WithRetry(1)
			id := c.session.v20.consoleSessionID
			var withheld atomic.Bool
			pc.setIntercept(func(pkt []byte) bool {
				_, _, pt, _, _, ok := protocol.ParseRMCPPlusHeader(pkt)
				if !ok || pt != ipmi || withheld.Swap(true) {
					return false
				}
				for seq := range uint8(64) {
					pc.inject(t, tt.forge(id, forgedChassisStatus(seq)))
				}
				return true
			})
			status, err := c.GetChassisStatus(context.Background())
			if err != nil {
				t.Fatalf("GetChassisStatus: %v", err)
			}
			if !withheld.Load() {
				t.Fatal("no request was withheld")
			}
			if status.PowerIsOn {
				t.Fatal("client accepted a forged Get Chassis Status response: power on")
			}
		})
	}
}

// forgedChassisStatus is a Get Chassis Status response payload reporting
// power on, for requester sequence seq.
func forgedChassisStatus(seq uint8) []byte {
	return []byte{
		0x81, uint8(types.NetFnChassisResponse) << 2, 0, // rqAddr, netFn, checksum (unchecked)
		0x20, seq << 2, 0x01, 0x00, // rsAddr, rqSeq, Get Chassis Status, completion code
		0x01, 0x00, 0x00, // power is on
		0, // checksum (unchecked)
	}
}

func newSpoofTestServer(t *testing.T, suite types.CipherSuiteID) (*Client, *peerPacketConn, *mock.FakeConsoleConn) {
	t.Helper()
	fake := &mock.FakeConsoleConn{}
	m := mock.New()
	m.SetConsole(&mock.Console{Conn: fake})
	b := bmc.New(bmc.DeviceInfo{IPMIVersion: 0x20}, [16]byte{}, m,
		bmc.WithClock(clock.Real), bmc.WithCipherSuites([]types.CipherSuiteID{suite}))
	user, err := b.Users.Add(2, "ADMIN")
	if err != nil {
		t.Fatalf("add user: %v", err)
	}
	user.SetPassword([]byte("ADMIN"))
	user.Enabled = true
	user.ChannelAccess[1] = bmc.UserChannelAccess{MaxPrivilege: bmc.PrivilegeLevelAdministrator, Enabled: true}

	l, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("udp listen: %v", err)
	}
	pc := &peerPacketConn{Conn: udp.Wrap(l)}
	srv := server.NewServer(b, pc)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(ctx) }()

	addr := l.LocalAddr().(*net.UDPAddr)
	c, err := NewClient(addr.IP.String(), addr.Port, "ADMIN", "ADMIN")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	c.WithInterface(InterfaceLanplus).WithCipherSuiteID(suite)
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c, pc, fake
}

// TestOpenSessionRandomConsoleID checks each session picks a fresh, non-zero
// remote console session ID: on suites without integrity it is all that
// ties a BMC packet to the session.
func TestOpenSessionRandomConsoleID(t *testing.T) {
	seen := map[uint32]bool{}
	for range 4 {
		c, _, _ := newSpoofTestServer(t, types.CipherSuiteID1)
		id := c.session.v20.consoleSessionID
		if id == 0 || seen[id] {
			t.Fatalf("console session ID %#08x reused or zero (seen %v)", id, seen)
		}
		seen[id] = true
	}
}
