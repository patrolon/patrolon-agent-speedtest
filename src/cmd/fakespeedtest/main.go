// Command fakespeedtest serves a made up Speedtest Tracker for development and
// demos. It is not built into the image.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/patrolon/patrolon-agent-speedtest/src/internal/speedtest/speedtesttest"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8098", "address to listen on")
	flag.Parse()
	server := &http.Server{Addr: *listen, Handler: speedtesttest.New(), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("fake Speedtest Tracker on http://%s, token %s", *listen, speedtesttest.Token)
	log.Fatal(server.ListenAndServe())
}
