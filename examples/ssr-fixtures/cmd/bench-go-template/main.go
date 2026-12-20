package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/gotemplatefixture"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address")
	flag.Parse()

	renderer, err := gotemplatefixture.NewRenderer()
	if err != nil {
		log.Fatalf("create native template renderer: %v", err)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	fmt.Fprintf(os.Stdout, "READY http://%s\n", ln.Addr().String())
	if err := http.Serve(ln, renderer); err != nil {
		log.Fatalf("serve: %v", err)
	}
}
