package main

import (
	"context"
	"log"

	"github.com/angristan/terraform-provider-trmnl/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
)

// Set by -ldflags at release time.
var version = "dev"

func main() {
	if err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/angristan/trmnl",
	}); err != nil {
		log.Fatal(err)
	}
}
