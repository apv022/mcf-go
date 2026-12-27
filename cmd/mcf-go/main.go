// Command mcf-go validates, inspects, compiles and exports MCF packages.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	mcf "github.com/apv022/mcf-go"
)

func main() {
	src, err := mcf.OpenFile(os.Args[1])
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	r, err := mcf.Parse(context.Background(), src, mcf.Options{})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	for _, d := range r.Diagnostics {
		fmt.Fprintln(os.Stderr, d)
	}
	e := json.NewEncoder(os.Stdout)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	e.Encode(r.Package)
	if !r.Valid {
		os.Exit(2)
	}
}
