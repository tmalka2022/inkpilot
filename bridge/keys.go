package main

import (
	"context"
	"log"
)

// quickKeys are the only keys the tablet may press: Claude Code navigation and prompt answers.
var quickKeys = map[string]bool{
	"esc": true, "enter": true, "up": true, "down": true, "tab": true, "shift+tab": true,
	"1": true, "2": true, "3": true, "ctrl+c": true,
}

func keyedReply(c *client, m inMsg, ok bool, msg string) {
	c.send(map[string]any{"t": "keyed", "addr": m.Addr, "key": m.Key, "ok": ok, "msg": msg})
}

func (s *Server) handleKey(c *client, m inMsg) {
	if !quickKeys[m.Key] {
		keyedReply(c, m, false, "key not allowed: "+m.Key)
		return
	}
	if m.Addr == "" || m.Addr != c.openAddr {
		keyedReply(c, m, false, "key refused: "+errNotOpen)
		return
	}
	select {
	case c.keyq <- m:
	default:
		keyedReply(c, m, false, "key refused: too many keys waiting")
	}
}

// dropKeys refuses the keys still waiting, so a key never lands in a session the user left.
func dropKeys(c *client) {
	for {
		select {
		case m := <-c.keyq:
			keyedReply(c, m, false, "key refused: "+errNotOpen)
		default:
			return
		}
	}
}

// keyWorker presses one client's keys one at a time, so down, down, enter keeps its order.
func (s *Server) keyWorker(ctx context.Context, c *client) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case m := <-c.keyq:
			err := s.src.Keys(ctx, m.Addr, []string{m.Key})
			log.Printf("client %s: key %s to %s: ok=%v %v", c.conn.RemoteAddr(), m.Key, m.Addr, err == nil, err)
			if err != nil {
				keyedReply(c, m, false, plainErr(err))
				continue
			}
			keyedReply(c, m, true, "")
		}
	}
}
