package lumix

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Found is a camera that answered discovery.
type Found struct {
	Host     string // IP address
	Server   string // SERVER header, usually names Panasonic
	Location string // UPnP description URL
}

// Discover looks for cameras on the local networks with SSDP: the camera runs
// a UPnP media server, so it answers a multicast M-SEARCH. It listens for the
// given time and returns one entry per responding Panasonic device.
func Discover(ctx context.Context, wait time.Duration) ([]Found, error) {
	const msg = "M-SEARCH * HTTP/1.1\r\n" +
		"HOST: 239.255.255.250:1900\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 1\r\n" +
		"ST: urn:schemas-upnp-org:device:MediaServer:1\r\n\r\n"
	group := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}

	// Send from every IPv4 interface address: the camera is often on a
	// second interface (its own access point) that is not the default route.
	var conns []*net.UDPConn
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.To4() == nil || ipn.IP.IsLoopback() {
			continue
		}
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ipn.IP})
		if err != nil {
			continue
		}
		conns = append(conns, conn)
	}
	if len(conns) == 0 {
		conn, err := net.ListenUDP("udp4", nil)
		if err != nil {
			return nil, err
		}
		conns = append(conns, conn)
	}

	deadline := time.Now().Add(wait)
	results := make(chan Found, 256)
	done := make(chan struct{}, len(conns))
	for _, conn := range conns {
		go func(conn *net.UDPConn) {
			defer func() { done <- struct{}{} }()
			defer conn.Close()
			conn.SetDeadline(deadline)
			for i := 0; i < 2; i++ {
				conn.WriteToUDP([]byte(msg), group)
			}
			buf := make([]byte, 4096)
			for {
				n, from, err := conn.ReadFromUDP(buf)
				if err != nil {
					return
				}
				resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(buf[:n])), nil)
				if err != nil {
					continue
				}
				resp.Body.Close()
				f := Found{Host: from.IP.String(), Server: resp.Header.Get("Server"), Location: resp.Header.Get("Location")}
				if u, err := url.Parse(f.Location); err == nil && u.Hostname() != "" {
					f.Host = u.Hostname()
				}
				select {
				case results <- f:
				default:
				}
			}
		}(conn)
	}

	var found []Found
	seen := map[string]bool{}
	for pending := len(conns); pending > 0; {
		select {
		case f := <-results:
			if !seen[f.Host] && isPanasonic(f) {
				seen[f.Host] = true
				found = append(found, f)
			}
		case <-done:
			pending--
		case <-ctx.Done():
			for _, c := range conns {
				c.Close()
			}
			return found, ctx.Err()
		}
	}
	for {
		select {
		case f := <-results:
			if !seen[f.Host] && isPanasonic(f) {
				seen[f.Host] = true
				found = append(found, f)
			}
		default:
			return found, nil
		}
	}
}

func isPanasonic(f Found) bool {
	s := bytes.ToLower([]byte(f.Server + " " + f.Location))
	return bytes.Contains(s, []byte("panasonic")) || bytes.Contains(s, []byte("lumix")) || bytes.Contains(s, []byte(":60606"))
}
