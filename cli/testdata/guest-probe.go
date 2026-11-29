// This program is compiled for both image platforms by TestGuestBuildAndPush.
package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) == 1 {
		child := exec.Command("/probe", "child")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		check(child.Run())
		return
	}
	switch os.Args[1] {
	case "child":
		check(os.WriteFile("/verified", []byte(runtime.GOARCH), 0644))
	case "mounts":
		data, err := os.ReadFile("/input")
		check(err)
		if os.WriteFile("/input", nil, 0644) == nil {
			panic("wrote to a read-only bind")
		}
		check(os.WriteFile("/work/"+runtime.GOARCH, data, 0644))
		fmt.Println(runtime.GOARCH, "stdout")
		fmt.Fprintln(os.Stderr, runtime.GOARCH, "stderr")
		os.Exit(23)
	case "echo-input":
		_, err := io.Copy(os.Stdout, os.Stdin)
		check(err)
		fmt.Fprint(os.Stderr, "separate stderr")
	case "tty":
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		check(err)
		tty.Close()
		fmt.Print("tty stdout")
		fmt.Fprint(os.Stderr, " and stderr")
	case "serve":
		serve()
	case "files":
		// What the container sees of its configs and secrets, none of which
		// it may change.
		for _, name := range os.Args[2:] {
			info, err := os.Stat(name)
			check(err)
			data, err := os.ReadFile(name)
			check(err)
			if os.WriteFile(name, nil, 0644) == nil {
				panic("wrote to " + name)
			}
			owner := info.Sys().(*syscall.Stat_t)
			fmt.Printf("%s %04o %d:%d %q\n", name, info.Mode().Perm(), owner.Uid, owner.Gid, data)
		}
	case "call":
		for _, address := range os.Args[2:] {
			call(address)
		}
	default:
		panic("unknown probe command")
	}
}

func serve() {
	tcp, err := net.Listen("tcp4", ":8042")
	check(err)
	defer tcp.Close()
	udp, err := net.ListenPacket("udp4", ":8043")
	check(err)
	defer udp.Close()
	fmt.Println("listening")

	conn, err := tcp.Accept()
	check(err)
	var request [4]byte
	_, err = io.ReadFull(conn, request[:])
	check(err)
	if string(request[:]) != "ping" {
		panic("unexpected TCP payload")
	}
	_, err = conn.Write([]byte("pong"))
	check(err)
	check(conn.Close())

	n, addr, err := udp.ReadFrom(request[:])
	check(err)
	if string(request[:n]) != "ping" {
		panic("unexpected UDP payload")
	}
	_, err = udp.WriteTo([]byte("pong"), addr)
	check(err)
}

// call reaches the TCP server of another container by its name. Until that
// server listens, a connection through the gateway is closed at once.
func call(address string) {
	var err error
	for range 100 {
		var conn net.Conn
		var reply [4]byte
		if conn, err = net.DialTimeout("tcp", address, 5*time.Second); err == nil {
			if _, err = conn.Write([]byte("ping")); err == nil {
				_, err = io.ReadFull(conn, reply[:])
			}
			conn.Close()
		}
		if err == nil {
			fmt.Println(string(reply[:]), "from", address)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	check(err)
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
