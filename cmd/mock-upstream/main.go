// Command mock-upstream runs an OpenAI-compatible fake provider for local
// testing and benchmarking. See package mockupstream for the modes.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/velocebackend/llm_gateway/internal/mockupstream"
)

func main() {
	addr := flag.String("addr", ":9000", "listen address")
	chunkInterval := flag.Duration("chunk-interval", 0, "pause between streamed chunks")
	slowDelay := flag.Duration("slow-delay", 2*time.Second, "delay used by the /slow/v1 mode")
	chunkSize := flag.Int("chunk-size", 0, "stream the reply in pieces of N bytes instead of words (0 = words)")
	flag.Parse()

	mock := &mockupstream.Server{ChunkInterval: *chunkInterval, SlowDelay: *slowDelay, ChunkSize: *chunkSize}
	srv := &http.Server{Addr: *addr, Handler: mock, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("mock upstream listening on %s (modes: /v1, /429/v1, /500/v1, /502/v1, /503/v1, /400/v1, /slow/v1, /no-usage/v1)", *addr)
	log.Fatal(srv.ListenAndServe())
}
