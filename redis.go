package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

type conn struct {
	net.Conn
	r *bufio.Reader
}
type Redis struct {
	addr string
	idle chan conn
}

var nilReply = errors.New("key does not exist")

func (s Redis) Do(args ...string) ([]byte, error) {
	var c conn
	select {
	case c = <-s.idle:
	default:
		n, e := net.DialTimeout("tcp", s.addr, time.Second)
		if e != nil {
			return nil, e
		}
		c = conn{n, bufio.NewReader(n)}
	}
	keep := false
	defer func() {
		if keep {
			select {
			case s.idle <- c:
				return
			default:
			}
		}
		c.Close()
	}()
	if e := c.SetDeadline(time.Now().Add(time.Second)); e != nil {
		return nil, e
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, e := c.Write(b.Bytes()); e != nil {
		return nil, e
	}
	line, e := c.r.ReadSlice('\n')
	if e != nil {
		return nil, e
	}
	if len(line) < 3 || line[len(line)-2] != '\r' {
		return nil, errors.New("invalid Redis reply")
	}
	body := line[1 : len(line)-2]
	switch line[0] {
	case '+', ':':
		keep = true
		return bytes.Clone(body), nil
	case '-':
		keep = true
		return nil, fmt.Errorf("redis: %s", body)
	case '$':
		n, e := strconv.Atoi(string(body))
		if e != nil || n < -1 || n > 65536 {
			return nil, errors.New("invalid Redis reply length")
		}
		if n == -1 {
			keep = true
			return nil, nilReply
		}
		out := make([]byte, n+2)
		if _, e = io.ReadFull(c.r, out); e != nil {
			return nil, e
		}
		if out[n] != '\r' || out[n+1] != '\n' {
			return nil, errors.New("invalid Redis terminator")
		}
		keep = true
		return out[:n], nil
	}
	return nil, errors.New("unexpected Redis reply")
}

const commit = `
local old=redis.call('GET',KEYS[1]) or ''
if old~=ARGV[1] then return 0 end
redis.call('SET',KEYS[1],ARGV[2],'EX',3600)
redis.call('SET',KEYS[2],ARGV[3],'EX',3600)
return 1
`
