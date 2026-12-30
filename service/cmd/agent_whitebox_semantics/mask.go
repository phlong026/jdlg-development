package main

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sort"

	"service/agent/whitebox"
)

func safeMaskName(raw string) bool {
	if raw == "" || len(raw) > 128 {
		return false
	}
	for _, ch := range raw {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}

func writeMasks(dir string, raw []byte, req request) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("mask directory missing or linked")
	}
	faces, err := parseOBJ(raw)
	if err != nil {
		return err
	}
	byIndex := map[int]component{}
	for _, c := range req.Components {
		if c.Index > 0 {
			byIndex[c.Index] = c
		}
	}
	ctx := context.Background()
	for _, shot := range req.Shots {
		if !safeMaskName(shot.ID) {
			return errors.New("unsafe mask shot name")
		}
		frame, err := whitebox.RenderSurfaces(ctx, faces, shot.Camera, width, height)
		if err != nil {
			return err
		}
		visible := map[int]bool{}
		for _, id := range frame.IDs {
			if _, ok := byIndex[id]; ok {
				visible[id] = true
			}
		}
		ids := make([]int, 0, len(visible))
		for id := range visible {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			component := byIndex[id]
			if !safeMaskName(component.ID) {
				return errors.New("unsafe mask component name")
			}
			mask := image.NewGray(image.Rect(0, 0, width, height))
			for i, pixelID := range frame.IDs {
				if pixelID == id {
					mask.SetGray(i%width, i/width, color.Gray{Y: 255})
				}
			}
			stream, err := os.OpenFile(filepath.Join(dir, shot.ID+"__"+component.ID+".png"),
				os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			if err := png.Encode(stream, mask); err != nil {
				stream.Close()
				return err
			}
			if err := stream.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}
