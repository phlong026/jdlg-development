// Command agent_room_review reads only validated observations from stdin.
// It does not open the original files or run any generation adapters.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"service/agent"
)

func run(in io.Reader, out io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil {
		return err
	}
	results, err := agent.ReviewRoomGeometry(context.Background(), data)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(results)
}
func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
