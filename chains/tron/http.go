package tron

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
)

// balanceOfSelector is the 4-byte selector of ERC20/TRC20 balanceOf(address).
var balanceOfSelector = common.FromHex("0x70a08231")

const httpQueryTimeout = 15 * time.Second

// querier is the set of on-chain reads the tron monitor needs.
type querier interface {
	// AccountBalance returns the TRX balance of a base58 address in sun.
	AccountBalance(ctx context.Context, addr string) (int64, error)
	// EnergyResource returns EnergyLimit and EnergyUsed of a base58 address.
	EnergyResource(ctx context.Context, addr string) (limit, used int64, err error)
	// TRC20Balance returns balanceOf(holder) on the token contract.
	TRC20Balance(ctx context.Context, holder, token common.Address) (*big.Int, error)
}

// httpQuerier queries tron through the HTTP endpoint configured in opts.apiUrl:
// account data via the full-node HTTP API (/wallet/*) and TRC20 balances via
// the eth-compatible JSON-RPC (eth_call). It replaces the TronGrid gRPC path,
// which gets rate limited (429) without an API key.
type httpQuerier struct {
	walletBase string
	hc         *http.Client
	eth        *ethclient.Client
}

func newHTTPQuerier(apiUrl string, eth *ethclient.Client) *httpQuerier {
	return &httpQuerier{
		walletBase: walletBaseURL(apiUrl),
		hc:         &http.Client{Timeout: httpQueryTimeout},
		eth:        eth,
	}
}

// walletBaseURL derives the /wallet API base from the JSON-RPC url. TronGrid
// style urls end with /jsonrpc while the wallet API lives at the host root.
func walletBaseURL(apiUrl string) string {
	base := strings.TrimRight(apiUrl, "/")
	return strings.TrimSuffix(base, "/jsonrpc")
}

func (q *httpQuerier) postWallet(ctx context.Context, path string, addr string, out interface{}) error {
	body, _ := json.Marshal(map[string]interface{}{"address": addr, "visible": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.walletBase+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := q.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: unexpected HTTP status %d: %s", path, resp.StatusCode, truncate(raw, 200))
	}
	var e struct {
		Error string `json:"Error"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return fmt.Errorf("%s: decode response: %w: %s", path, err, truncate(raw, 200))
	}
	if e.Error != "" {
		return fmt.Errorf("%s: %s", path, e.Error)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: decode response: %w", path, err)
	}
	return nil
}

func (q *httpQuerier) AccountBalance(ctx context.Context, addr string) (int64, error) {
	var out struct {
		Balance int64 `json:"balance"`
	}
	// An account that was never activated comes back as {} => balance 0.
	if err := q.postWallet(ctx, "/wallet/getaccount", addr, &out); err != nil {
		return 0, err
	}
	return out.Balance, nil
}

func (q *httpQuerier) EnergyResource(ctx context.Context, addr string) (int64, int64, error) {
	var out struct {
		EnergyLimit int64 `json:"EnergyLimit"`
		EnergyUsed  int64 `json:"EnergyUsed"`
	}
	if err := q.postWallet(ctx, "/wallet/getaccountresource", addr, &out); err != nil {
		return 0, 0, err
	}
	return out.EnergyLimit, out.EnergyUsed, nil
}

func (q *httpQuerier) TRC20Balance(ctx context.Context, holder, token common.Address) (*big.Int, error) {
	data := append(append([]byte{}, balanceOfSelector...), common.LeftPadBytes(holder.Bytes(), 32)...)
	ret, err := q.eth.CallContract(ctx, ethereum.CallMsg{To: &token, Data: data}, nil)
	if err != nil {
		return nil, err
	}
	if len(ret) < 32 {
		return nil, fmt.Errorf("balanceOf: short return data (%d bytes)", len(ret))
	}
	return new(big.Int).SetBytes(ret[:32]), nil
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
