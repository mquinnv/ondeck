package main

import (
	"context"
	"strconv"
	"strings"
)

// swClaimFormat is what claimClient asks of each tmux client.
const swClaimFormat = "#{client_name}\t#{client_activity}\t#{client_session}"

// swLobbyClients is lobbyClientsFn for real: tmux's clients as they are now.
func swLobbyClients() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	return swTmux(ctx, "list-clients", "-F", swClaimFormat)
}

// typedLobbyClient is the client on the lobby last typed in, from out
// (swClaimFormat lines). tmux counts activity in whole seconds: on a tie
// current wins, then the lowest name. "" when no client is on the lobby.
func typedLobbyClient(out, lobby, current string) string {
	best, bestAt := "", int64(0)
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] == "" || f[2] != lobby {
			continue
		}
		at, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			continue
		}
		if best == "" || at > bestAt || at == bestAt && best != current && (f[0] == current || f[0] < best) {
			best, bestAt = f[0], at
		}
	}
	return best
}

// claimClient makes the conductor drive the client the user is typing in,
// for a pick that is about to move one. resolveClient keeps a client for as
// long as it is attached, and one can stay attached with its window gone, or
// sit in another window: the pick would move that one, out of sight. Asked
// of tmux now rather than read off the snapshot, which can predate the
// user's arrival by a poll. When tmux does not say, nothing changes.
//
// The escort and the origin were the other client's, so they go; its session
// is not snoozed, as nobody walked away from it.
//
// It returns the client tmux says was typed in, "" when tmux does not say.
func (m *swModel) claimClient() string {
	if m.lobbyClientsFn == nil || m.snap.Lobby == "" {
		return ""
	}
	out, err := m.lobbyClientsFn()
	if err != nil {
		return ""
	}
	c := typedLobbyClient(out, m.snap.Lobby, m.cond.client)
	if c == "" || c == m.cond.client {
		return c
	}
	m.cond.client, m.cond.phase, m.cond.escortee = c, swParked, ""
	m.cond.clearPaused()
	m.arrivedFrom = ""
	return c
}
