package tron

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/mapprotocol/monitor/internal/chain"
	"github.com/mapprotocol/monitor/internal/config"
	"github.com/mapprotocol/monitor/pkg/util"
	"github.com/pkg/errors"
)

var (
	wei = big.NewFloat(1000000)

	// alarmFn is swapped in tests.
	alarmFn = util.Alarm
)

const (
	// With config.BalanceRetryInterval = 60s: first alarm after ~5 minutes of
	// failures, then once an hour while it keeps failing.
	queryFailAlarmRounds  = 5
	queryFailRepeatRounds = 60
)

type Monitor struct {
	*chain.Common
	conn                  *Connection
	heightCount           int64
	balance, syncedHeight *big.Int
	timestamp             int64
	balMapping            map[string]float64
	q                     querier
	failures              map[string]int // consecutive query failures per check
}

func NewMonitor(cs *chain.Common, tronConn *Connection) *Monitor {
	return &Monitor{
		Common:       cs,
		conn:         tronConn,
		balance:      new(big.Int),
		syncedHeight: new(big.Int),
		balMapping:   make(map[string]float64),
		q:            newHTTPQuerier(cs.Cfg.ApiUrl, cs.Conn.Client()),
		failures:     make(map[string]int),
	}
}

func (m *Monitor) Sync() error {
	m.Log.Debug("Starting listener...")
	m.Wg.Add(1)
	go func() {
		defer m.Wg.Done()
		if err := m.sync(); err != nil {
			m.Log.Error("Polling Account balance failed", "err", err)
		}
	}()

	return nil
}

func (m *Monitor) sync() error {
	for {
		select {
		case <-m.Stop:
			return errors.New("polling terminated")
		default:
			snap := m.Snapshot()
			waterLine, ok := new(big.Int).SetString(snap.WaterLine, 10)
			if !ok {
				m.SysErr <- fmt.Errorf("%s waterLine Not Number", snap.Name)
				return nil
			}

			for _, ele := range snap.From {
				if ele == "" {
					continue
				}
				m.checkBalance(ele, "unknown", waterLine, true)
			}

			for _, ele := range snap.Users {
				wl, ok := new(big.Int).SetString(ele.WaterLine, 10)
				if !ok {
					m.SysErr <- fmt.Errorf("%s waterLine Not Number", snap.Name)
					return nil
				}
				for _, addr := range strings.Split(ele.From, ",") {
					m.checkBalance(addr, ele.Group, wl, false)
				}
			}

			m.checkEnergy(snap.Energies)
			for _, ct := range snap.ContractToken {
				m.checkToken(ct.Address, ct.Tokens)
			}

			if !chain.SleepWithStop(m.Stop, config.BalanceRetryInterval) {
				return errors.New("polling terminated")
			}
		}
	}
}

func (m *Monitor) checkBalance(form, group string, waterLine *big.Int, report bool) {
	ctx, cancel := context.WithTimeout(context.Background(), httpQueryTimeout)
	defer cancel()
	sun, err := m.q.AccountBalance(ctx, form)
	if err != nil {
		m.Log.Error("CheckBalance GetAccount failed", "account", form, "err", err)
		m.queryFailed("balance:"+form, fmt.Sprintf("check=balance addr=%s", form), err)
		return
	}
	m.querySucceeded("balance:" + form)
	balance, _ := big.NewFloat(0).Quo(big.NewFloat(0).SetInt64(sun), wei).Float64()
	m.Log.Info("CheckBalance, account detail", "account", form, "balance", balance)
	if balance < float64(waterLine.Int64()) {
		alarmFn(context.Background(),
			fmt.Sprintf("Balance Less than %d Balance,chains=%s group=%s addr=%s balance=%0.4f",
				waterLine.Int64(), m.Cfg.Name, group, form, balance))
		return
	}

}

func (m *Monitor) checkEnergy(energies []config.Energy) {
	for _, ele := range energies {
		ctx, cancel := context.WithTimeout(context.Background(), httpQueryTimeout)
		limit, used, err := m.q.EnergyResource(ctx, ele.Address)
		cancel()
		if err != nil {
			m.Log.Error("CheckEnergy GetAccountResource failed", "account", ele.Address, "err", err)
			m.queryFailed("energy:"+ele.Address, fmt.Sprintf("check=energy addr=%s", ele.Address), err)
			continue
		}
		m.querySucceeded("energy:" + ele.Address)
		m.Log.Info("CheckEnergy, account detail", "account", ele.Address, "energy", limit, "used", used)
		if (limit - used) < ele.Waterline {
			alarmFn(context.Background(),
				fmt.Sprintf("Energy Less than %d,chains=%s addr=%s energy=%d", ele.Waterline, m.Cfg.Name, ele.Address, limit-used))
			continue
		}
	}
}

// checkToken checks TRC20 balances held by holderAddr. Both holderAddr and the
// token addresses may be configured as tron base58 (T...) or 0x hex; alarms
// always show the tron base58 form.
func (m *Monitor) checkToken(holderAddr string, tokens []config.EthToken) {
	holder, holderErr := parseTronAddress(holderAddr)
	display := holderAddr
	if holderErr == nil {
		display = tronBase58(holder)
	}
	for _, tk := range tokens {
		key := "token:" + holderAddr + ":" + tk.Addr
		desc := fmt.Sprintf("check=token token=%s addr=%s", tk.Name, display)
		if holderErr != nil {
			m.Log.Error("CheckToken invalid holder address", "addr", holderAddr, "err", holderErr)
			m.queryFailed(key, desc, holderErr)
			continue
		}
		token, err := parseTronAddress(tk.Addr)
		if err != nil {
			m.Log.Error("CheckToken invalid token address", "token", tk.Name, "err", err)
			m.queryFailed(key, desc, err)
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), httpQueryTimeout)
		ret, err := m.q.TRC20Balance(ctx, holder, token)
		cancel()
		if err != nil {
			m.Log.Error("CheckToken TRC20ContractBalance failed", "err", err, "token", tk.Name)
			m.queryFailed(key, desc, err)
			continue
		}
		m.querySucceeded(key)

		wei := tk.Wei
		if wei == 0 {
			wei = 18
		}

		overage, _ := new(big.Float).Quo(new(big.Float).SetInt(ret), util.ToWeiFloat(int64(1), int(wei))).Float64()
		m.Log.Info("Get Token result", "token", tk.Name, "overage", overage, "holder", display, "addr", tronBase58(token))
		if overage < tk.WaterLine {
			alarmFn(context.Background(),
				fmt.Sprintf("Token Less than %0.4f waterLine ,chains=%s token=%s addr=%s overage=%0.4f", tk.WaterLine, m.Cfg.Name, tk.Name, display, overage))
		}
	}
}

// queryFailed counts consecutive failures of one check and alarms once it has
// failed queryFailAlarmRounds times in a row, then again every
// queryFailRepeatRounds rounds while it keeps failing. Without this a broken
// RPC silently disables the waterline alarms.
func (m *Monitor) queryFailed(key, desc string, err error) {
	m.failures[key]++
	n := m.failures[key]
	if n < queryFailAlarmRounds || (n-queryFailAlarmRounds)%queryFailRepeatRounds != 0 {
		return
	}
	alarmFn(context.Background(),
		fmt.Sprintf("Query failed %d times in a row,chains=%s %s err=%s", n, m.Cfg.Name, desc, truncate([]byte(err.Error()), 200)))
}

func (m *Monitor) querySucceeded(key string) {
	if n := m.failures[key]; n >= queryFailAlarmRounds {
		m.Log.Info("Query recovered", "check", key, "failedRounds", n)
	}
	delete(m.failures, key)
}
