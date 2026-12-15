package client

import (
	"errors"
	"fmt"

	"github.com/bougou/go-ipmi/pkg/crypto"
	"github.com/bougou/go-ipmi/pkg/types"
)

var errInboundRejected = errors.New("inbound packet rejected")

// verifyInbound20 checks that an inbound packet belongs to the active RMCP+
// session. Once the session is active, the BMC addresses packets to the
// client's session ID (v2.0§13.6), authenticates them with K1 when the suite
// has integrity (§13.28.4), and encrypts them when it has confidentiality
// (§13.29). SOL payloads carry the protection their activation requested
// (Table 24-2). Anything else may be spoofed by whoever can reach the
// client's UDP port, so it is rejected. A packet that claims an AuthCode
// must carry a valid one. Setup packets before activation pass; RAKP
// authenticates them.
//
// pkt is the whole datagram, rmcp its unpacked form.
func (c *Client) verifyInbound20(pkt []byte, rmcp *types.Rmcp) error {
	c.lock()
	defer c.unlock()
	if !c.v20 || c.session.v20.state != types.SessionStateActive {
		return nil
	}
	if rmcp.ASF != nil {
		return nil // presence ping/pong is sessionless (§13.2.4)
	}
	s := rmcp.Session20
	if s == nil {
		return fmt.Errorf("%w: not an RMCP+ session packet", errInboundRejected)
	}
	h := s.SessionHeader20
	if h.SessionID != c.session.v20.consoleSessionID {
		return fmt.Errorf("%w: session ID %#08x, want %#08x", errInboundRejected, h.SessionID, c.session.v20.consoleSessionID)
	}
	wantEnc := c.session.v20.cryptAlg != types.CryptAlg_None
	wantAuth := c.session.v20.integrityAlg != types.IntegrityAlg_None
	if h.PayloadType == types.PayloadTypeSOL {
		wantEnc = wantEnc && c.session.v20.solEncrypted
		wantAuth = wantAuth && c.session.v20.solAuthenticated
	}
	if wantEnc && !h.PayloadEncrypted {
		return fmt.Errorf("%w: payload not encrypted", errInboundRejected)
	}
	if !wantAuth && !h.PayloadAuthenticated {
		return nil
	}
	if !h.PayloadAuthenticated {
		return fmt.Errorf("%w: payload not authenticated", errInboundRejected)
	}
	n, ok := crypto.IntegrityAuthCodeLen(c.session.v20.integrityAlg)
	if !ok {
		return fmt.Errorf("%w: unsupported integrity algorithm %#02x", errInboundRejected, uint8(c.session.v20.integrityAlg))
	}
	hdrLen := types.SessionHeader20SizeMin
	if h.PayloadType == types.PayloadTypeOEM {
		hdrLen = types.SessionHeader20SizeMax
	}
	// Pad Length and Next Header follow the payload, then the AuthCode.
	// Like ipmitool, take the AuthCode from the end of the packet and
	// authenticate everything from Auth Type up to it.
	const rmcpHeaderLen = 4
	if len(pkt) < rmcpHeaderLen+hdrLen+int(h.PayloadLength)+2+n {
		return fmt.Errorf("%w: packet too short for AuthCode", errInboundRejected)
	}
	authCodeStart := len(pkt) - n
	want, err := crypto.SessionIntegrityAuthCode(c.session.v20.integrityAlg, pkt[rmcpHeaderLen:authCodeStart], c.session.v20.k1, c.Password)
	if err != nil {
		return fmt.Errorf("%w: %w", errInboundRejected, err)
	}
	if len(want) != n || !crypto.Equal(want, pkt[authCodeStart:]) {
		return fmt.Errorf("%w: AuthCode mismatch", errInboundRejected)
	}
	return nil
}
