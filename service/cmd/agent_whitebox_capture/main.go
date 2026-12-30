// Command agent_whitebox_capture plans and renders one supplementary whitebox
// evidence shot. It never submits an effect-image request.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"service/agent/whitebox"
)

const (
	width                    = 960
	height                   = 720
	maxRequestBytes          = 1 << 20
	maxSceneBytes            = 64 << 20
	minTargetUnoccluded      = .75
	minDiscriminatorFraction = .005
	minDiscriminatorClear    = .50
)

type subject struct {
	RequiredSurface string `json:"required_surface,omitempty"`
	ID              string `json:"id"`
	Index           int    `json:"index"`
}

type request struct {
	ID                    string          `json:"id"`
	Report                string          `json:"report"`
	ReportSHA256          string          `json:"report_sha256"`
	OBJ                   string          `json:"obj"`
	OBJSHA256             string          `json:"obj_sha256"`
	Floor                 string          `json:"floor"`
	OriginalRoom          string          `json:"original_room"`
	Original              whitebox.Camera `json:"original_camera"`
	Target                subject         `json:"target"`
	Discriminators        []subject       `json:"discriminators"`
	StandingRooms         []string        `json:"standing_rooms"`
	TargetFractionCurrent float64         `json:"target_fraction_current"`
	TargetFractionGoal    float64         `json:"target_fraction_goal"`
	MinimumFrameScale     float64         `json:"minimum_frame_scale"`
	ProblemEdges          []string        `json:"problem_edges"`
}

type exactMetric struct {
	Surface      *whitebox.SurfaceEvidence `json:"surface,omitempty"`
	ID           string                    `json:"id"`
	Index        int                       `json:"index"`
	Pixels       int                       `json:"pixels"`
	Fraction     float64                   `json:"fraction"`
	Unoccluded   float64                   `json:"unoccluded"`
	Visible      bool                      `json:"visible"`
	Box          [4]float64                `json:"box"`
	TouchesFrame []string                  `json:"touches_frame"`
}

type candidate struct {
	requestedSurface     string
	ViewingRoom          string             `json:"viewing_room"`
	Camera               whitebox.Camera    `json:"camera"`
	SeedCamera           whitebox.Camera    `json:"seed_camera"`
	Planner              whitebox.PhotoPlan `json:"planner"`
	Target               exactMetric        `json:"target"`
	Discriminators       []exactMetric      `json:"discriminators"`
	ResolvedProblemEdges []string           `json:"resolved_problem_edges"`
	Standing             bool               `json:"standing"`
	WithinLensAndAngle   bool               `json:"within_lens_and_angle"`
	Accepted             bool               `json:"accepted"`
	Reasons              []string           `json:"reasons"`
	FrameScale           float64            `json:"frame_scale"`
	RefinementTried      int                `json:"refinement_tried"`
}

type artifact struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

type maskArtifact struct {
	ID string `json:"id"`
	artifact
}

type captureResult struct {
	Version             string          `json:"version"`
	ID                  string          `json:"id"`
	ComponentID         string          `json:"component_id"`
	RequestSHA256       string          `json:"request_sha256"`
	Floor               string          `json:"floor"`
	Scale               float64         `json:"scale"`
	ReportSHA256        string          `json:"report_sha256"`
	OBJSHA256           string          `json:"obj_sha256"`
	ViewingRoom         string          `json:"viewing_room"`
	OriginalRoom        string          `json:"original_room"`
	Camera              whitebox.Camera `json:"camera"`
	OriginalCamera      whitebox.Camera `json:"original_camera"`
	Selected            candidate       `json:"selected"`
	Candidates          []candidate     `json:"candidates"`
	FailedRooms         []string        `json:"failed_rooms"`
	Whitebox            artifact        `json:"whitebox"`
	Evidence            artifact        `json:"evidence"`
	Masks               []maskArtifact  `json:"masks"`
	EffectImagegenCalls int             `json:"effect_imagegen_calls"`
}

func digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func safeName(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	return strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func readRegular(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("missing, linked or oversized input")
	}
	stream, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, limit+1))
	if err != nil || int64(len(raw)) != info.Size() || info.Size() > limit {
		return nil, errors.New("cannot read complete input")
	}
	return raw, nil
}

func parseRequest(path string) (request, []byte, error) {
	var req request
	raw, err := readRegular(path, maxRequestBytes)
	if err != nil {
		return req, nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return req, nil, errors.New("invalid capture request")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return req, nil, errors.New("extra capture request data")
	}
	validEdges := []string{"left", "top", "right", "bottom"}
	seenRoom := map[string]bool{}
	for _, room := range req.StandingRooms {
		if !safeName(room) || seenRoom[room] {
			return req, nil, errors.New("invalid or repeated standing room")
		}
		seenRoom[room] = true
	}
	if !safeName(req.ID) || !validDigest(req.ReportSHA256) || !validDigest(req.OBJSHA256) ||
		!filepath.IsAbs(req.Report) || !filepath.IsAbs(req.OBJ) || !safeName(req.Floor) ||
		!safeName(req.OriginalRoom) || !seenRoom[req.OriginalRoom] ||
		req.Target.Index <= 0 || !safeName(req.Target.ID) ||
		!slices.Contains([]string{"", "front", "opening"}, req.Target.RequiredSurface) ||
		!(req.TargetFractionGoal >= .0015 && req.TargetFractionGoal <= 1) ||
		req.TargetFractionCurrent < 0 || req.TargetFractionCurrent > 1 ||
		req.TargetFractionCurrent > req.TargetFractionGoal ||
		!(req.MinimumFrameScale >= 1 && req.MinimumFrameScale <= 100) ||
		len(req.Discriminators) > 7 {
		return req, nil, errors.New("incomplete capture request")
	}
	seen := map[int]bool{req.Target.Index: true}
	seenID := map[string]bool{req.Target.ID: true}
	for _, item := range req.Discriminators {
		if item.RequiredSurface != "" || item.Index <= 0 || !safeName(item.ID) || seen[item.Index] || seenID[item.ID] {
			return req, nil, errors.New("invalid discriminator")
		}
		seen[item.Index] = true
		seenID[item.ID] = true
	}
	seenEdge := map[string]bool{}
	for _, edge := range req.ProblemEdges {
		if !slices.Contains(validEdges, edge) || seenEdge[edge] {
			return req, nil, errors.New("invalid problem edge")
		}
		seenEdge[edge] = true
	}
	return req, raw, nil
}

func loadScene(req request) (*whitebox.Scene, float64, error) {
	reportRaw, err := readRegular(req.Report, maxSceneBytes)
	if err != nil || digest(reportRaw) != req.ReportSHA256 {
		return nil, 0, errors.New("report digest mismatch")
	}
	objRaw, err := readRegular(req.OBJ, maxSceneBytes)
	if err != nil || digest(objRaw) != req.OBJSHA256 {
		return nil, 0, errors.New("OBJ digest mismatch")
	}
	var report struct {
		Floors []json.RawMessage `json:"floors"`
	}
	if json.Unmarshal(reportRaw, &report) != nil {
		return nil, 0, errors.New("invalid report")
	}
	var selected json.RawMessage
	var scale float64
	var floorOBJ string
	for _, raw := range report.Floors {
		var meta struct {
			ID    string  `json:"id"`
			Scale float64 `json:"scale"`
			OBJ   string  `json:"obj"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.ID == req.Floor {
			selected, scale, floorOBJ = raw, meta.Scale, meta.OBJ
			break
		}
	}
	if len(selected) == 0 || filepath.Base(req.OBJ) != floorOBJ ||
		!(scale >= .0001 && scale <= 1) {
		return nil, 0, errors.New("floor and OBJ do not match")
	}
	var scene whitebox.Scene
	if json.Unmarshal(selected, &scene) != nil {
		return nil, 0, errors.New("invalid floor geometry")
	}
	faces, maxID, err := whitebox.ParseOBJ(objRaw)
	if err != nil {
		return nil, 0, err
	}
	scene.Mesh = &whitebox.Mesh{Parts: make([]whitebox.Part, maxID), Faces: faces}
	return &scene, scale, nil
}

func sceneForViewingRoom(scene *whitebox.Scene, room string, ids []int) (*whitebox.Scene, error) {
	if scene == nil || !slices.Contains(scene.Rooms, room) {
		return nil, errors.New("standing room missing")
	}
	clone := *scene
	clone.Components = slices.Clone(scene.Components)
	wanted := map[int]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	found := map[int]bool{}
	for i := range clone.Components {
		component := &clone.Components[i]
		if !wanted[component.Index] {
			continue
		}
		found[component.Index] = true
		component.Rooms = slices.Clone(component.Rooms)
		if !slices.Contains(component.Rooms, room) {
			component.Rooms = append(component.Rooms, room)
		}
	}
	if len(found) != len(wanted) {
		return nil, errors.New("captured subject missing from floor inventory")
	}
	return &clone, nil
}

func measureID(frame whitebox.Frame, imageWidth, imageHeight int, id string, index, isolated int) exactMetric {
	result := exactMetric{ID: id, Index: index, TouchesFrame: []string{}}
	minX, minY := imageWidth, imageHeight
	maxX, maxY := -1, -1
	touched := map[string]bool{}
	for i, value := range frame.IDs {
		if value != index {
			continue
		}
		x, y := i%imageWidth, i/imageWidth
		result.Pixels++
		minX, maxX = min(minX, x), max(maxX, x)
		minY, maxY = min(minY, y), max(maxY, y)
		if x == 0 {
			touched["left"] = true
		}
		if y == 0 {
			touched["top"] = true
		}
		if x == imageWidth-1 {
			touched["right"] = true
		}
		if y == imageHeight-1 {
			touched["bottom"] = true
		}
	}
	result.Fraction = float64(result.Pixels) / float64(imageWidth*imageHeight)
	result.Visible = result.Pixels > 0
	if isolated > 0 {
		result.Unoccluded = float64(result.Pixels) / float64(isolated)
	}
	if result.Pixels > 0 {
		result.Box = [4]float64{
			100 * float64(minX) / float64(imageWidth),
			100 * float64(minY) / float64(imageHeight),
			100 * float64(maxX+1) / float64(imageWidth),
			100 * float64(maxY+1) / float64(imageHeight),
		}
	}
	for _, edge := range []string{"left", "top", "right", "bottom"} {
		if touched[edge] {
			result.TouchesFrame = append(result.TouchesFrame, edge)
		}
	}
	return result
}

func assessCandidate(candidate *candidate, req request) {
	candidate.Reasons = []string{}
	candidate.requestedSurface = req.Target.RequiredSurface
	add := func(reason string) {
		if !slices.Contains(candidate.Reasons, reason) {
			candidate.Reasons = append(candidate.Reasons, reason)
		}
	}
	if !meetsSurface(candidate.Target.Surface, req.Target.RequiredSurface) {
		add("required_surface_missing")
	}
	if candidate.Target.Fraction < req.TargetFractionGoal {
		add("target_too_small")
	}
	if candidate.Target.Unoccluded < minTargetUnoccluded {
		add("target_occluded")
	}
	for _, item := range candidate.Discriminators {
		if item.Fraction < minDiscriminatorFraction || item.Unoccluded < minDiscriminatorClear {
			add("discriminator_not_clear")
		}
	}
	if candidate.Camera == req.Original {
		add("same_as_original_camera")
	}
	if !candidate.Standing || !candidate.WithinLensAndAngle {
		add("pose_constraints")
	}
	if req.TargetFractionCurrent > 0 {
		candidate.FrameScale = math.Round(1000*candidate.Target.Fraction/req.TargetFractionCurrent) / 1000
	}
	for _, edge := range req.ProblemEdges {
		if !slices.Contains(candidate.Target.TouchesFrame, edge) {
			candidate.ResolvedProblemEdges = append(candidate.ResolvedProblemEdges, edge)
		}
	}
	if len(req.ProblemEdges) > 0 {
		if len(candidate.ResolvedProblemEdges) == 0 {
			add("original_bad_edge_not_resolved")
		}
	} else {
		linearScale := math.Inf(1)
		if req.TargetFractionCurrent > 0 {
			linearScale = math.Sqrt(candidate.Target.Fraction / req.TargetFractionCurrent)
		}
		if linearScale+1e-9 < req.MinimumFrameScale {
			add("insufficient_improvement")
		}
	}
	candidate.Accepted = len(candidate.Reasons) == 0
}

func facesByID(faces []whitebox.Face, index int) []whitebox.Face {
	var out []whitebox.Face
	for _, face := range faces {
		if face.ID == index {
			out = append(out, face)
		}
	}
	return out
}

func candidateScore(candidate candidate) float64 {
	score := .2 * float64(len(candidate.Reasons)*-1)
	score += 20 * min(1, candidate.Target.Fraction/.02)
	score += 10 * candidate.Target.Unoccluded
	score += 8 * float64(len(candidate.Discriminators))
	score += 4 * float64(len(candidate.ResolvedProblemEdges))
	if candidate.Accepted {
		score += 200
	}
	if safeArea(candidate.Target) {
		score += 60
	}
	score -= 8 * float64(len(candidate.Target.TouchesFrame))
	if candidate.Standing {
		score += 5
	}
	return score
}

func safeArea(metric exactMetric) bool {
	box := metric.Box
	return box[2] > box[0] && box[3] > box[1] &&
		box[0] >= 10 && box[1] >= 10 && box[2] <= 90 && box[3] <= 90
}

func betterCandidate(a, b candidate) bool {
	if a.Accepted != b.Accepted {
		return a.Accepted
	}
	if a.Accepted && a.requestedSurface == "opening" && b.requestedSurface == "opening" {
		if aFull, bFull := completeFrame(a.Target.Surface), completeFrame(b.Target.Surface); aFull != bFull {
			return aFull
		}
	}
	as, bs := candidateScore(a), candidateScore(b)
	if as == bs && a.Accepted && a.requestedSurface != "" && a.requestedSurface == b.requestedSurface {
		return a.Target.Surface.InFrame > b.Target.Surface.InFrame
	}
	return as > bs
}

func cameraAngles(camera whitebox.Camera) (float64, float64) {
	dx, dy, dz := camera.Look[0]-camera.Eye[0], camera.Look[1]-camera.Eye[1], camera.Eye[2]-camera.Look[2]
	return math.Atan2(dy, dx), math.Atan2(dz, math.Hypot(dx, dy))
}

func clamp(value, low, high float64) float64 {
	return min(high, max(low, value))
}

func cameraAtAngles(eye whitebox.Vec, yaw, pitch, fov float64) whitebox.Camera {
	dx, dy := math.Cos(yaw), math.Sin(yaw)
	return whitebox.Camera{
		Eye: eye,
		Look: whitebox.Vec{
			eye[0] + dx, eye[1] + dy, eye[2] - math.Tan(pitch),
		},
		FOV: fov,
	}
}

func subjectCenter(scene *whitebox.Scene, ids []int) (whitebox.Vec, bool) {
	lo := whitebox.Vec{math.Inf(1), math.Inf(1), math.Inf(1)}
	hi := whitebox.Vec{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	found := false
	for _, id := range ids {
		for _, face := range facesByID(scene.Mesh.Faces, id) {
			found = true
			for _, point := range []whitebox.Vec{face.A, face.B, face.C} {
				for axis := range point {
					lo[axis] = min(lo[axis], point[axis])
					hi[axis] = max(hi[axis], point[axis])
				}
			}
		}
	}
	if !found {
		return whitebox.Vec{}, false
	}
	return whitebox.Vec{(lo[0] + hi[0]) / 2, (lo[1] + hi[1]) / 2, (lo[2] + hi[2]) / 2}, true
}

func aimCamera(eye, center whitebox.Vec, originalHeading, fov float64) whitebox.Camera {
	dx, dy, dz := center[0]-eye[0], center[1]-eye[1], eye[2]-center[2]
	yaw := math.Atan2(dy, dx)
	delta := turnAngle(yaw-originalHeading) * 180 / math.Pi
	yaw = originalHeading + clamp(delta, -60, 60)*math.Pi/180
	pitch := clamp(math.Atan2(dz, math.Hypot(dx, dy)), -20*math.Pi/180, 20*math.Pi/180)
	return cameraAtAngles(eye, yaw, pitch, fov)
}

func turnAngle(value float64) float64 {
	return math.Remainder(value, 2*math.Pi)
}

func refinementCameras(scene *whitebox.Scene, req request, plan whitebox.PhotoPlan) []whitebox.Camera {
	var result []whitebox.Camera
	seen := map[whitebox.Camera]bool{}
	add := func(camera whitebox.Camera) {
		if !seen[camera] {
			seen[camera] = true
			result = append(result, camera)
		}
	}
	add(plan.Camera)
	originalHeading, _ := cameraAngles(req.Original)
	allIDs := []int{req.Target.Index}
	for _, item := range req.Discriminators {
		allIDs = append(allIDs, item.Index)
	}
	for _, ids := range [][]int{{req.Target.Index}, allIDs} {
		center, ok := subjectCenter(scene, ids)
		if !ok {
			continue
		}
		for _, fov := range []float64{plan.Camera.FOV, 96} {
			view := aimCamera(plan.Camera.Eye, center, originalHeading, fov)
			add(view)
			if req.Target.RequiredSurface == "opening" {
				// A door's centre may expose only one vertical edge. Inspect
				// both ends of the vertical field for a header or sill.
				yaw, _ := cameraAngles(view)
				for _, pitch := range []float64{0, -10, 10, -20, 20} {
					add(cameraAtAngles(view.Eye, yaw, pitch*math.Pi/180, fov))
				}
			}
		}
	}
	seedYaw, seedPitch := cameraAngles(plan.Camera)
	for _, yawDelta := range []float64{-6, -4, -2, 0, 2, 4, 6} {
		for _, pitchDelta := range []float64{-4, -2, 0, 2, 4} {
			delta := turnAngle(seedYaw-originalHeading+yawDelta*math.Pi/180) * 180 / math.Pi
			yaw := originalHeading + clamp(delta, -60, 60)*math.Pi/180
			pitch := clamp(seedPitch+pitchDelta*math.Pi/180, -20*math.Pi/180, 20*math.Pi/180)
			for _, fov := range []float64{plan.Camera.FOV, 96} {
				add(cameraAtAngles(plan.Camera.Eye, yaw, pitch, clamp(fov, 56, 96)))
			}
		}
	}
	return result
}

func measureCandidate(ctx context.Context, scene *whitebox.Scene, req request, room string,
	plan whitebox.PhotoPlan, camera whitebox.Camera, imageWidth, imageHeight int, target targetGeometry) (candidate, error) {
	frame, err := whitebox.RenderSurfaces(ctx, scene.Mesh.Faces, camera, imageWidth, imageHeight)
	if err != nil {
		return candidate{}, err
	}
	yaw, pitch := cameraAngles(camera)
	originalYaw, _ := cameraAngles(req.Original)
	yawDelta := math.Abs(turnAngle(yaw-originalYaw) * 180 / math.Pi)
	result := candidate{
		ViewingRoom: room, Camera: camera, SeedCamera: plan.Camera, Planner: plan,
		Standing: plan.Selected.Standing,
		WithinLensAndAngle: camera.Eye[2] >= 1.1 && camera.Eye[2] <= 1.65 &&
			camera.FOV >= 56 && camera.FOV <= 96 &&
			math.Abs(pitch*180/math.Pi) <= 20.0001 && yawDelta <= 60.0001,
	}
	subjects := append([]subject{req.Target}, req.Discriminators...)
	for _, item := range subjects {
		group := target.faces
		if item.Index != req.Target.Index {
			group = facesByID(scene.Mesh.Faces, item.Index)
		}
		alone, err := whitebox.RenderSurfaces(ctx, group, camera, imageWidth, imageHeight)
		if err != nil {
			return candidate{}, err
		}
		isolated := 0
		for _, id := range alone.IDs {
			if id == item.Index {
				isolated++
			}
		}
		metric := measureID(
			whitebox.Frame{IDs: frame.IDs}, imageWidth, imageHeight, item.ID, item.Index, isolated)
		if item.Index == req.Target.Index {
			metric.Surface = target.measure(frame, camera, imageWidth, imageHeight)
			result.Target = metric
		} else {
			result.Discriminators = append(result.Discriminators, metric)
		}
	}
	assessCandidate(&result, req)
	return result, nil
}

func candidateForRoom(ctx context.Context, scene *whitebox.Scene, scale float64, req request, room string) (candidate, error) {
	ids := []int{req.Target.Index}
	for _, item := range req.Discriminators {
		ids = append(ids, item.Index)
	}
	planningScene, err := sceneForViewingRoom(scene, room, ids)
	if err != nil {
		return candidate{}, err
	}
	plan, err := whitebox.PlanPhoto(ctx, planningScene, room, scale, req.Original, ids)
	if err != nil {
		return candidate{}, err
	}
	target, err := prepareTarget(scene, scale, req.Target)
	if err != nil {
		return candidate{}, err
	}
	cameras := refinementCameras(scene, req, plan)
	previews := make([]candidate, 0, len(cameras))
	for _, camera := range cameras {
		item, err := measureCandidate(ctx, scene, req, room, plan, camera, 320, 240, target)
		if err != nil {
			return candidate{}, err
		}
		previews = append(previews, item)
	}
	slices.SortStableFunc(previews, func(a, b candidate) int {
		if betterCandidate(a, b) {
			return -1
		}
		if betterCandidate(b, a) {
			return 1
		}
		return cmp.Compare(a.Camera.Eye[0], b.Camera.Eye[0])
	})
	limit := min(6, len(previews))
	finals := make([]candidate, 0, limit)
	for _, preview := range previews[:limit] {
		item, err := measureCandidate(ctx, scene, req, room, plan, preview.Camera, width, height, target)
		if err != nil {
			return candidate{}, err
		}
		item.RefinementTried = len(cameras)
		finals = append(finals, item)
	}
	best := finals[0]
	for _, item := range finals[1:] {
		if betterCandidate(item, best) {
			best = item
		}
	}
	return best, nil
}

func planCapture(ctx context.Context, scene *whitebox.Scene, scale float64, req request) (candidate, []candidate, []string, error) {
	var candidates []candidate
	var failed []string
	for _, room := range req.StandingRooms {
		item, err := candidateForRoom(ctx, scene, scale, req, room)
		if err != nil {
			failed = append(failed, room+": "+err.Error())
			continue
		}
		candidates = append(candidates, item)
		if item.Accepted {
			return item, candidates, failed, nil
		}
	}
	if len(candidates) == 0 {
		return candidate{}, nil, failed, errors.New("no legal supplementary camera found")
	}
	best := candidates[0]
	for _, item := range candidates[1:] {
		if candidateScore(item) > candidateScore(best) {
			best = item
		}
	}
	return best, candidates, failed, nil
}

func encodePNG(value image.Image) ([]byte, error) {
	var out bytes.Buffer
	if err := png.Encode(&out, value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func maskImage(frame whitebox.Frame, index int) *image.Gray {
	out := image.NewGray(image.Rect(0, 0, width, height))
	for i, id := range frame.IDs {
		if id == index {
			out.SetGray(i%width, i/width, color.Gray{Y: 255})
		}
	}
	return out
}

func annotate(frame whitebox.Frame, target int, discriminators []int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(out, out.Bounds(), frame.Image, image.Point{}, draw.Src)
	palette := []color.RGBA{
		{R: 0, G: 158, B: 208, A: 255},
		{R: 225, G: 148, B: 0, A: 255},
		{R: 0, G: 148, B: 104, A: 255},
		{R: 100, G: 92, B: 200, A: 255},
	}
	colors := map[int]color.RGBA{target: {R: 255, G: 0, B: 168, A: 255}}
	for i, id := range discriminators {
		colors[id] = palette[i%len(palette)]
	}
	group := func(id int) int {
		if _, ok := colors[id]; ok {
			return id
		}
		return 0
	}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			i := y*width + x
			current := group(frame.IDs[i])
			if current == 0 {
				continue
			}
			edge := x < 2 || y < 2 || x >= width-2 || y >= height-2 ||
				group(frame.IDs[y*width+x-2]) != current ||
				group(frame.IDs[y*width+x+2]) != current ||
				group(frame.IDs[(y-2)*width+x]) != current ||
				group(frame.IDs[(y+2)*width+x]) != current
			if edge {
				out.SetRGBA(x, y, colors[current])
				continue
			}
			old := out.RGBAAt(x, y)
			ink := colors[current]
			out.SetRGBA(x, y, color.RGBA{
				R: uint8((75*int(old.R) + 25*int(ink.R)) / 100),
				G: uint8((75*int(old.G) + 25*int(ink.G)) / 100),
				B: uint8((75*int(old.B) + 25*int(ink.B)) / 100),
				A: 255,
			})
		}
	}
	return out
}

func writeExclusive(path string, raw []byte) error {
	stream, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = stream.Write(raw); err == nil {
		err = stream.Sync()
	}
	return errors.Join(err, stream.Close())
}

func run(ctx context.Context, requestPath, out string) (captureResult, error) {
	req, requestRaw, err := parseRequest(requestPath)
	if err != nil {
		return captureResult{}, err
	}
	scene, scale, err := loadScene(req)
	if err != nil {
		return captureResult{}, err
	}
	selected, candidates, failed, err := planCapture(ctx, scene, scale, req)
	if err != nil {
		return captureResult{}, err
	}
	frame, err := whitebox.Render(ctx, scene.Mesh.Faces, selected.Camera, width, height)
	if err != nil {
		return captureResult{}, err
	}
	if err = os.Mkdir(out, 0o700); err != nil {
		return captureResult{}, err
	}
	if err = os.Mkdir(filepath.Join(out, "masks"), 0o700); err != nil {
		return captureResult{}, err
	}
	whiteboxBytes, err := encodePNG(frame.Image)
	if err != nil {
		return captureResult{}, err
	}
	evidenceBytes, err := encodePNG(annotate(frame, req.Target.Index, func() []int {
		ids := make([]int, 0, len(req.Discriminators))
		for _, item := range req.Discriminators {
			ids = append(ids, item.Index)
		}
		return ids
	}()))
	if err != nil {
		return captureResult{}, err
	}
	result := captureResult{
		Version: "whitebox-capture-v1", ID: req.ID, ComponentID: req.Target.ID,
		RequestSHA256: digest(requestRaw), Floor: req.Floor, Scale: scale,
		ReportSHA256: req.ReportSHA256, OBJSHA256: req.OBJSHA256,
		ViewingRoom: selected.ViewingRoom, OriginalRoom: req.OriginalRoom,
		Camera: selected.Camera, OriginalCamera: req.Original,
		Selected: selected, Candidates: candidates, FailedRooms: failed,
		Whitebox:            artifact{File: "whitebox.png", SHA256: digest(whiteboxBytes)},
		Evidence:            artifact{File: "evidence.png", SHA256: digest(evidenceBytes)},
		EffectImagegenCalls: 0,
	}
	if err = writeExclusive(filepath.Join(out, result.Whitebox.File), whiteboxBytes); err != nil {
		return captureResult{}, err
	}
	if err = writeExclusive(filepath.Join(out, result.Evidence.File), evidenceBytes); err != nil {
		return captureResult{}, err
	}
	for _, item := range append([]subject{req.Target}, req.Discriminators...) {
		raw, err := encodePNG(maskImage(frame, item.Index))
		if err != nil {
			return captureResult{}, err
		}
		name := "masks/" + item.ID + ".png"
		if err = writeExclusive(filepath.Join(out, filepath.FromSlash(name)), raw); err != nil {
			return captureResult{}, err
		}
		result.Masks = append(result.Masks, maskArtifact{
			ID:       item.ID,
			artifact: artifact{File: name, SHA256: digest(raw)},
		})
	}
	metadata, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return captureResult{}, err
	}
	if err = writeExclusive(filepath.Join(out, "capture.json"), append(metadata, '\n')); err != nil {
		return captureResult{}, err
	}
	return result, nil
}

func main() {
	requestPath := flag.String("request", "", "supplementary whitebox capture request JSON")
	out := flag.String("out", "", "new output directory for one whitebox capture")
	flag.Parse()
	if *requestPath == "" || *out == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, err := run(ctx, *requestPath, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
