// This program is compiled for both image platforms by TestGuestBuildAndPush.
package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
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

func check(err error) {
	if err != nil {
		panic(err)
	}
}
