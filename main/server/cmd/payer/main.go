// Command payer runs the simulated insurance company.
package main

import (
	"context"
	"log"

	"bettr-dashboard/internal/payer"
	"bettr-dashboard/internal/platform"
)

func main() {
	h, err := payer.Handler()
	if err == nil {
		err = platform.Serve(context.Background(), platform.Getenv("PAYER_ADDR", ":8082"), h)
	}
	if err != nil {
		log.Fatal(err)
	}
}
