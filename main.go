package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/the-maldridge/terraform-provider-aoss/internal/provider"
)

var version string = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "set to true to run the provider with support for debuggers like delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/the-maldridge/aoss",
		Debug:   debug,
	})
	// Log out of a session kept open for reuse; see CloseSessions.
	provider.CloseSessions()
	if err != nil {
		log.Fatal(err)
	}
}
