package tron

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ChainSafe/log15"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/mapprotocol/monitor/internal/chain"
	"github.com/mapprotocol/monitor/internal/config"
)

// fakeTronNode serves /wallet/* and JSON-RPC eth_call like a tron full node.
func fakeTronNode(t *testing.T, usdtRaw string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/wallet/getaccount":
			var req map[string]interface{}
			_ = json.Unmarshal(body, &req)
			if req["address"] == "Tbad" {
				_, _ = io.WriteString(w, `{"Error":"invalid address"}`)
				return
			}
			_, _ = io.WriteString(w, `{"address":"TEwy","balance":346539709}`)
		case "/wallet/getaccountresource":
			_, _ = io.WriteString(w, `{"freeNetLimit":600,"EnergyUsed":7398882,"EnergyLimit":15110955}`)
		case "/jsonrpc":
			var req struct {
				ID     json.RawMessage   `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(body, &req)
			if req.Method != "eth_call" {
				t.Errorf("unexpected method %s", req.Method)
			}
			var call struct {
				To    string `json:"to"`
				Data  string `json:"data"`
				Input string `json:"input"`
			}
			_ = json.Unmarshal(req.Params[0], &call)
			data := call.Data + call.Input
			want := "0x70a08231" + strings.Repeat("0", 24) + "86fc60663dd6d64c5b5f2cab80c118945b878018"
			if !strings.EqualFold(data, want) && !strings.EqualFold(data, want+want[2:]) {
				t.Errorf("eth_call data = %s, want %s", data, want)
			}
			if !strings.EqualFold(call.To, "0xa614f803b6fd780986a42c78ec9c7f77e6ded13c") {
				t.Errorf("eth_call to = %s", call.To)
			}
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":"`+usdtRaw+`"}`)
		default:
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
}

func TestWalletBaseURL(t *testing.T) {
	cases := map[string]string{
		"https://api.trongrid.io/jsonrpc":              "https://api.trongrid.io",
		"https://api.trongrid.io/jsonrpc/":             "https://api.trongrid.io",
		"https://cf-rpc.omniservice.dev/compass/tron":  "https://cf-rpc.omniservice.dev/compass/tron",
		"https://cf-rpc.omniservice.dev/compass/tron/": "https://cf-rpc.omniservice.dev/compass/tron",
	}
	for in, want := range cases {
		if got := walletBaseURL(in); got != want {
			t.Errorf("walletBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHTTPQuerier(t *testing.T) {
	srv := fakeTronNode(t, "0x0000000000000000000000000000000000000000000000000000000a5482a5df")
	defer srv.Close()
	eth, err := ethclient.Dial(srv.URL + "/jsonrpc")
	if err != nil {
		t.Fatal(err)
	}
	q := newHTTPQuerier(srv.URL+"/jsonrpc", eth)
	ctx := context.Background()

	bal, err := q.AccountBalance(ctx, "TEwy")
	if err != nil || bal != 346539709 {
		t.Fatalf("AccountBalance = %d, %v", bal, err)
	}
	if _, err := q.AccountBalance(ctx, "Tbad"); err == nil || !strings.Contains(err.Error(), "invalid address") {
		t.Fatalf("AccountBalance(Tbad) err = %v, want node Error", err)
	}

	limit, used, err := q.EnergyResource(ctx, "TT6G")
	if err != nil || limit != 15110955 || used != 7398882 {
		t.Fatalf("EnergyResource = %d/%d, %v", limit, used, err)
	}

	got, err := q.TRC20Balance(ctx,
		common.HexToAddress("0x86fc60663dD6D64C5b5F2Cab80c118945B878018"),
		common.HexToAddress("0xA614F803B6FD780986A42C78EC9C7F77E6DED13C"))
	if err != nil || got.Cmp(big.NewInt(44367521247)) != 0 {
		t.Fatalf("TRC20Balance = %v, %v", got, err)
	}

	bad := newHTTPQuerier(srv.URL+"/nope", eth)
	if _, err := bad.AccountBalance(ctx, "TEwy"); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected 429 error, got %v", err)
	}
}

type stubQuerier struct {
	balErr   error
	tokenBal *big.Int
	tokenErr error

	calls               int
	gotHolder, gotToken common.Address
}

func (s *stubQuerier) AccountBalance(context.Context, string) (int64, error) {
	return 1_000_000_000, s.balErr
}
func (s *stubQuerier) EnergyResource(context.Context, string) (int64, int64, error) {
	return 100, 0, nil
}
func (s *stubQuerier) TRC20Balance(_ context.Context, holder, token common.Address) (*big.Int, error) {
	s.calls++
	s.gotHolder, s.gotToken = holder, token
	return s.tokenBal, s.tokenErr
}

func newTestMonitor(q querier) (*Monitor, *[]string) {
	var alarms []string
	alarmFn = func(_ context.Context, msg string) { alarms = append(alarms, msg) }
	m := &Monitor{
		Common:   &chain.Common{Cfg: &config.OptConfig{Name: "tron"}, Log: log15.New()},
		q:        q,
		failures: make(map[string]int),
	}
	return m, &alarms
}

func TestCheckTokenBelowWaterLineAlarms(t *testing.T) {
	const holderHex, holderBase58 = "0x86fc60663dD6D64C5b5F2Cab80c118945B878018", "TNGwtCGXTU3kDuf4sCqFkFv2rB3Qai6g5b"
	cases := []struct{ name, holder, token string }{
		{"hex config", holderHex, usdtHex},
		{"base58 config", holderBase58, usdtBase58},
		{"mixed config", holderBase58, usdtHex},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubQuerier{tokenBal: big.NewInt(44367521247)}
			m, alarms := newTestMonitor(stub)
			m.checkToken(tc.holder, []config.EthToken{{Name: "USDT", Addr: tc.token, WaterLine: 50000, Wei: 6}})
			if stub.gotHolder != common.HexToAddress(holderHex) || stub.gotToken != common.HexToAddress(usdtHex) {
				t.Fatalf("queried holder=%s token=%s", stub.gotHolder.Hex(), stub.gotToken.Hex())
			}
			if len(*alarms) != 1 {
				t.Fatalf("alarms = %v", *alarms)
			}
			msg := (*alarms)[0]
			for _, want := range []string{"token=USDT", "addr=" + holderBase58 + " ", "overage=44367.5212"} {
				if !strings.Contains(msg, want) {
					t.Errorf("alarm %q missing %q", msg, want)
				}
			}
		})
	}
}

func TestCheckTokenInvalidAddressAlarmsViaFailureCounter(t *testing.T) {
	stub := &stubQuerier{tokenBal: big.NewInt(1)}
	m, alarms := newTestMonitor(stub)
	for i := 0; i < queryFailAlarmRounds; i++ {
		m.checkToken("Tnot-valid", []config.EthToken{{Name: "USDT", Addr: usdtHex, WaterLine: 50000, Wei: 6}})
	}
	if stub.calls != 0 {
		t.Fatalf("should not query with an invalid holder, got %d calls", stub.calls)
	}
	if len(*alarms) != 1 || !strings.Contains((*alarms)[0], "invalid tron address") {
		t.Fatalf("alarms = %v", *alarms)
	}
}

func TestQueryFailureAlarmsAfterConsecutiveRounds(t *testing.T) {
	stub := &stubQuerier{tokenErr: errors.New("429 Too Many Requests")}
	m, alarms := newTestMonitor(stub)
	tokens := []config.EthToken{{Name: "USDT", Addr: "0xA614F803B6FD780986A42C78EC9C7F77E6DED13C", WaterLine: 50000, Wei: 6}}
	holder := "0x86fc60663dD6D64C5b5F2Cab80c118945B878018"

	for i := 1; i < queryFailAlarmRounds; i++ {
		m.checkToken(holder, tokens)
	}
	if len(*alarms) != 0 {
		t.Fatalf("alarmed too early: %v", *alarms)
	}
	m.checkToken(holder, tokens)
	if len(*alarms) != 1 || !strings.Contains((*alarms)[0], "Query failed 5 times") || !strings.Contains((*alarms)[0], "token=USDT") {
		t.Fatalf("alarms = %v", *alarms)
	}

	// no repeat until queryFailRepeatRounds more failures
	for i := 1; i < queryFailRepeatRounds; i++ {
		m.checkToken(holder, tokens)
	}
	if len(*alarms) != 1 {
		t.Fatalf("repeated too early: %d alarms", len(*alarms))
	}
	m.checkToken(holder, tokens)
	if len(*alarms) != 2 {
		t.Fatalf("expected repeat alarm, got %d", len(*alarms))
	}

	// success resets the counter
	stub.tokenErr, stub.tokenBal = nil, big.NewInt(60_000_000_000)
	m.checkToken(holder, tokens)
	if len(m.failures) != 0 || len(*alarms) != 2 {
		t.Fatalf("failures=%v alarms=%d", m.failures, len(*alarms))
	}
}

func TestBalanceFailureCountsPerAddress(t *testing.T) {
	m, alarms := newTestMonitor(&stubQuerier{balErr: errors.New("boom")})
	for i := 0; i < queryFailAlarmRounds; i++ {
		m.checkBalance("TA", "g", big.NewInt(1), false)
		m.checkBalance("TB", "g", big.NewInt(1), false)
	}
	if len(*alarms) != 2 {
		t.Fatalf("want one alarm per address, got %v", *alarms)
	}
}
