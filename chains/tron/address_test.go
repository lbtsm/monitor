package tron

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// USDT on tron mainnet: TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t == 41a614f803b6fd780986a42c78ec9c7f77e6ded13c
const (
	usdtBase58 = "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"
	usdtHex    = "0xA614F803B6FD780986A42C78EC9C7F77E6DED13C"
)

func TestTronBase58(t *testing.T) {
	if got := tronBase58(common.HexToAddress(usdtHex)); got != usdtBase58 {
		t.Fatalf("tronBase58 = %s, want %s", got, usdtBase58)
	}
}

func TestParseTronAddress(t *testing.T) {
	want := common.HexToAddress(usdtHex)
	for _, in := range []string{
		usdtBase58,
		usdtHex,
		"0xa614f803b6fd780986a42c78ec9c7f77e6ded13c",
		"a614f803b6fd780986a42c78ec9c7f77e6ded13c",
		"41a614f803b6fd780986a42c78ec9c7f77e6ded13c",
		" " + usdtBase58 + " ",
	} {
		got, err := parseTronAddress(in)
		if err != nil || got != want {
			t.Errorf("parseTronAddress(%q) = %s, %v", in, got.Hex(), err)
		}
	}

	for _, in := range []string{
		"",
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6x", // bad checksum
		"0x1234",
		"not-an-address",
	} {
		if _, err := parseTronAddress(in); err == nil {
			t.Errorf("parseTronAddress(%q) should fail", in)
		}
	}
}

func TestParseTronAddressRoundTrip(t *testing.T) {
	holder := common.HexToAddress("0x86fc60663dD6D64C5b5F2Cab80c118945B878018")
	b58 := tronBase58(holder)
	if b58 == "" || b58[0] != 'T' {
		t.Fatalf("tronBase58 = %q", b58)
	}
	got, err := parseTronAddress(b58)
	if err != nil || got != holder {
		t.Fatalf("round trip %s -> %s, %v", b58, got.Hex(), err)
	}
	t.Logf("%s => %s", holder.Hex(), b58)
}
