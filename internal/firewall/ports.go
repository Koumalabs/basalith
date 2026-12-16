package firewall

import (
	"fmt"
	"strconv"
	"strings"
)

// PortProto is a port and its protocol, "tcp" or "udp".
type PortProto struct {
	Port  int
	Proto string
}

// String writes "443/tcp".
func (p PortProto) String() string { return strconv.Itoa(p.Port) + "/" + p.Proto }

// ParsePortProto reads "443", "443/tcp" or "51820/udp"; a bare port is TCP.
func ParsePortProto(s string) (PortProto, error) {
	bad := fmt.Errorf("%s: use a port between 1 and 65535, optionally followed by /tcp or /udp", s)
	num, proto, hasProto := strings.Cut(strings.TrimSpace(s), "/")
	if !hasProto {
		proto = "tcp"
	}
	proto = strings.ToLower(proto)
	if num == "" || strings.Trim(num, "0123456789") != "" || (proto != "tcp" && proto != "udp") {
		return PortProto{}, bad
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 || n > 65535 {
		return PortProto{}, bad
	}
	return PortProto{Port: n, Proto: proto}, nil
}
