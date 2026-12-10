package harness

import (
	"io"
	"math/rand/v2"
	"net"
	"sync"
)

// proxy forwards TCP connections to the current server and can cut them at any moment, including
// mid-frame, to simulate flaky networks. Its target changes when the server restarts.
type proxy struct {
	ln     net.Listener
	mu     sync.Mutex
	target string
	conns  map[net.Conn]net.Conn
	cuts   int
}

func newProxy() (*proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &proxy{ln: ln, conns: map[net.Conn]net.Conn{}}
	go p.accept()
	return p, nil
}

func (p *proxy) addr() string { return p.ln.Addr().String() }

func (p *proxy) setTarget(addr string) {
	p.mu.Lock()
	p.target = addr
	p.mu.Unlock()
}

func (p *proxy) accept() {
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		target := p.target
		p.mu.Unlock()
		server, err := net.Dial("tcp", target)
		if err != nil {
			client.Close()
			continue
		}
		p.mu.Lock()
		p.conns[client] = server
		p.mu.Unlock()
		go p.pipe(client, server)
	}
}

func (p *proxy) pipe(client, server net.Conn) {
	done := make(chan struct{}, 2)
	go func() { io.Copy(server, client); done <- struct{}{} }()
	go func() { io.Copy(client, server); done <- struct{}{} }()
	<-done
	p.drop(client)
}

func (p *proxy) drop(client net.Conn) {
	p.mu.Lock()
	server, ok := p.conns[client]
	delete(p.conns, client)
	p.mu.Unlock()
	if ok {
		client.Close()
		server.Close()
	}
}

// cut closes each live connection with probability frac.
func (p *proxy) cut(frac float64, rng *rand.Rand) {
	p.mu.Lock()
	var victims []net.Conn
	for c := range p.conns {
		if rng.Float64() < frac {
			victims = append(victims, c)
		}
	}
	p.cuts += len(victims)
	p.mu.Unlock()
	for _, c := range victims {
		p.drop(c)
	}
}

func (p *proxy) cutCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cuts
}

func (p *proxy) close() {
	p.ln.Close()
	p.cut(1, rand.New(rand.NewPCG(0, 0)))
}
