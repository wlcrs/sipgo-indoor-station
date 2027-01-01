package media

import (
	"fmt"
	"net"
	"strconv"
	"sync"
)

// PortAllocator reserves free local UDP ports in [minPort, maxPort] for door-station RTP.
type PortAllocator struct {
	mu      sync.Mutex
	minPort int
	maxPort int
	used    map[int]struct{}
}

// NewPortAllocator creates an allocator for the inclusive range [minPort, maxPort].
func NewPortAllocator(minPort, maxPort int) *PortAllocator {
	if minPort <= 0 {
		minPort = 40000
	}
	if maxPort < minPort {
		maxPort = minPort
	}
	return &PortAllocator{
		minPort: minPort,
		maxPort: maxPort,
		used:    make(map[int]struct{}),
	}
}

// Allocate finds and reserves an available UDP port bound on bindIP.
func (a *PortAllocator) Allocate(bindIP string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	for port := a.minPort; port <= a.maxPort; port++ {
		if _, busy := a.used[port]; busy {
			continue
		}
		addr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(bindIP, strconv.Itoa(port)))
		if err != nil {
			continue
		}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			continue
		}
		_ = conn.Close()
		a.used[port] = struct{}{}
		return port, nil
	}
	return 0, fmt.Errorf("no free RTP UDP ports available in range %d-%d", a.minPort, a.maxPort)
}

// Release marks a previously allocated port as available again.
func (a *PortAllocator) Release(port int) {
	if port <= 0 {
		return
	}
	a.mu.Lock()
	delete(a.used, port)
	a.mu.Unlock()
}
