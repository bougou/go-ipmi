package client

import "errors"

// ErrRAKPAuthentication reports that a RAKP authentication code or integrity check did not match.
var ErrRAKPAuthentication = errors.New("RAKP authentication failed")

// ErrNoSOLStream reports that no SOL stream is running to take a request.
var ErrNoSOLStream = errors.New("SOL stream is not running")
