// Command agent_room_review reads observations or one PDF from stdin.
// It never opens user paths or runs generation adapters.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"service/agent"
	"service/component"
	"strconv"
	"time"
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

func stream[T any](in io.Reader, out io.Writer, review func(context.Context, []byte, func(T) error) error) error {
	data, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	return review(context.Background(), data, func(result T) error { return enc.Encode(result) })
}

func runWhitebox(in io.Reader, out io.Writer) error {
	return stream(in, out, agent.ReviewRoomWhiteboxes)
}
func runFloorbox(in io.Reader, out io.Writer) error {
	return stream(in, out, agent.ReviewFloorWhiteboxes)
}

func runWorkflow(in io.Reader, out io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil {
		return err
	}
	b, err := agent.PrepareRoomWorkflow(context.Background(), data)
	if err != nil {
		return err
	}
	_, err = out.Write(append(b, '\n'))
	return err
}

// The offline importer asks the same local renderer as read_document for
// one specific page. Binary output is compared byte for byte with the worker.
func runSourcePage(in io.Reader, out io.Writer, key string, r component.PDFPageRenderer) error {
	n, err := strconv.Atoi(key)
	if err != nil || n < 1 || n > 500 || strconv.Itoa(n) != key {
		return component.ErrPDFRenderInvalid
	}
	const limit = 20 << 20
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > limit {
		return component.ErrPDFRenderInvalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sizes, err := r.PageSizes(ctx, data)
	if err != nil {
		return err
	}
	page, _, _, err := agent.RenderDocumentPage(ctx, r, data, sizes, n)
	if err != nil {
		return err
	}
	_, err = out.Write(page)
	return err
}

func main() {
	execute := run
	if len(os.Args) == 3 && os.Args[1] == "--source-page" {
		execute = func(in io.Reader, out io.Writer) error {
			return runSourcePage(in, out, os.Args[2], component.NewConstrainedPDFRenderer())
		}
	} else if len(os.Args) == 2 && os.Args[1] == "--preflight" {
		execute = runPreflight
	} else if len(os.Args) == 2 && os.Args[1] == "--delivery" {
		execute = runDelivery
	} else if len(os.Args) == 2 && os.Args[1] == "--workflow" {
		execute = runWorkflow
	} else if len(os.Args) == 2 && os.Args[1] == "--visual" {
		execute = runVisual
	} else if len(os.Args) == 2 && os.Args[1] == "--whitebox" {
		execute = runWhitebox
	} else if len(os.Args) == 2 && os.Args[1] == "--floorbox" {
		execute = runFloorbox
	} else if len(os.Args) == 2 && os.Args[1] == "--studio" {
		execute = func(in io.Reader, out io.Writer) error { return stream(in, out, agent.ReviewRoomStudio) }
	} else if len(os.Args) == 2 && os.Args[1] == "--joint" {
		execute = func(in io.Reader, out io.Writer) error { return stream(in, out, agent.ReviewRoomJoint) }
	} else if len(os.Args) == 2 && os.Args[1] == "--profiles" {
		execute = runProfiles
	} else if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: agent_room_review [--source-page N|--preflight|--delivery|--workflow|--visual|--whitebox|--floorbox|--studio|--joint|--profiles]")
		os.Exit(2)
	}
	if err := execute(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
