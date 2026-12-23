package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"time"
)

var version = "dev"

func run(c config) error {
	var proxies []*proxy
	global := newPolicy(c)
	for _, r := range c.Rules {
		p, err := listen(r, global)
		if err != nil {
			return err
		}
		defer p.listener.Close()
		proxies = append(proxies, p)
	}
	// Limit open file descriptors, buffers and partially read handshakes.
	slots := make(chan struct{}, 4096)
	failed := make(chan error, len(proxies))
	log.Printf("全局 SNI 规则数 %d，%s", len(global.allow), global.status())
	for _, p := range proxies {
		log.Printf("%s 开始监听", p.Listen)
		go func() { failed <- p.serve(slots) }()
	}

	// A successful systemctl restart means every configured port is bound.
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return <-failed
	}
	conn, err := net.Dial("unixgram", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	var report strings.Builder
	notify := func(prefix string) error {
		report.Reset()
		report.WriteString(prefix + "STATUS=全局 " + global.status())
		for _, p := range proxies {
			report.WriteString(" / ")
			report.WriteString(p.status())
			if report.Len() > 3000 {
				report.WriteString(" …")
				break
			}
		}
		conn.SetWriteDeadline(time.Now().Add(time.Second))
		_, err := conn.Write([]byte(report.String()))
		return err
	}
	if err := notify("READY=1\n"); err != nil {
		return err
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case err := <-failed:
			return err
		case <-ticker.C:
			_ = notify("")
		}
	}
}

func main() {
	log.SetFlags(0)
	path := flag.String("config", "/etc/tcpfwd/config.json", "配置路径")
	check := flag.Bool("check", false, "仅检查配置")
	action := flag.String("wizard", "", "菜单操作 menu/init/add/edit/delete/list/sni/rate/normalize")
	showVersion := flag.Bool("version", false, "显示版本")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	var c config
	var err error
	if *action != "init" {
		c, err = readConfig(*path)
		if err != nil {
			log.Fatal(err)
		}
	}
	switch {
	case *check:
		fmt.Printf("配置有效，共 %d 条规则\n", len(c.Rules))
	case *action != "":
		if err := wizard(c, *action); err != nil {
			log.Fatal(err)
		}
	default:
		log.Printf("tcpfwd %s", version)
		if err := run(c); err != nil {
			log.Fatal(err)
		}
	}
}
