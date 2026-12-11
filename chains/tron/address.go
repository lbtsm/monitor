package tron

import (
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/lbtsm/gotron-sdk/pkg/address"
)

const tronAddressPrefix = 0x41

// parseTronAddress accepts either a tron base58 address (T...) or a 20-byte
// hex address (0x..., or 41-prefixed tron hex) and returns the 20-byte form
// used by JSON-RPC eth_call.
func parseTronAddress(s string) (common.Address, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "T") {
		a, err := address.Base58ToAddress(s)
		if err != nil {
			return common.Address{}, fmt.Errorf("invalid tron address %q: %w", s, err)
		}
		return common.BytesToAddress(a.Bytes()[1:]), nil
	}

	h := strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if len(h) == 2*(common.AddressLength+1) && strings.HasPrefix(h, "41") {
		h = h[2:]
	}
	if !common.IsHexAddress(h) {
		return common.Address{}, fmt.Errorf("invalid tron address %q", s)
	}
	return common.HexToAddress(h), nil
}

// tronBase58 formats a 20-byte address as a tron base58 address (T...).
func tronBase58(a common.Address) string {
	return address.Address(append([]byte{tronAddressPrefix}, a.Bytes()...)).String()
}
