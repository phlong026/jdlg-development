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

func evaluate[T any](in io.Reader, out io.Writer, check func(context.Context, []byte) ([]T, error)) error {
	data, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil {
		return err
	}
	results, err := check(context.Background(), data)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(results)
}

func run(in io.Reader, out io.Writer) error {
	return evaluate(in, out, agent.ReviewRoomGeometry)
}

func runPreflight(in io.Reader, out io.Writer) error {
	return evaluate(in, out, agent.CheckRoomPreflight)
}

func runDelivery(in io.Reader, out io.Writer) error {
	return evaluate(in, out, agent.ReviewRoomDelivery)
}

func runVisual(in io.Reader, out io.Writer) error { return evaluate(in, out, agent.ReviewRoomVisuals) }

func runWhitebox(in io.Reader, out io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	return agent.ReviewRoomWhiteboxes(context.Background(), data, func(result agent.RoomWhiteModel) error { return enc.Encode(result) })
}

func main() {
	execute := run
	if len(os.Args) == 2 && os.Args[1] == "--preflight" {
		execute = runPreflight
	} else if len(os.Args) == 2 && os.Args[1] == "--delivery" {
		execute = runDelivery
	} else if len(os.Args) == 2 && os.Args[1] == "--visual" {
		execute = runVisual
	} else if len(os.Args) == 2 && os.Args[1] == "--whitebox" {
		execute = runWhitebox
	} else if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: agent_room_review [--preflight|--delivery|--visual|--whitebox]")
		os.Exit(2)
	}
	if err := execute(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
