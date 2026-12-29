package model

import "encoding/json"

// A SQL queue marker alone cannot revoke a dispatch timestamp or a stored
// result. Old contradictory records remain readable for reconciliation.
func contradictoryDrawQueue(task *AIDrawTask) bool {
	if task.AgentRunID == nil {
		return (task.Status == "pending" || task.Status == "processing") && task.ResultPayload.String != ""
	}
	return task.DispatchState == "queued" && (task.DispatchedAt != nil || task.ResultPayload.String != "")
}

// Validate incomplete private uploads as well as completed images. A raw
// object can legitimately lack a preview while watermarking is unresolved.
func drawCheckpointImages(task *AIDrawTask, raw json.RawMessage) (map[int]AgentStoredImage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var manifest AgentImageManifest
	if decodeAgentArtifactJSON(raw, &manifest, 32<<10) != nil || manifest.Version != 1 || int64(len(manifest.Images)) > task.RequestedCount {
		return nil, ErrAIDrawInvalid
	}
	images := make(map[int]AgentStoredImage, len(manifest.Images))
	var hasPreview bool
	for _, image := range manifest.Images {
		_, duplicate := images[image.Index]
		if image.Index < 0 || int64(image.Index) >= task.RequestedCount || duplicate || ValidateAgentStoredObject(image.Raw, task.UserID, task.TaskNo, "raw") != nil || image.Preview == nil && image.Thumbnail != nil {
			return nil, ErrAIDrawInvalid
		}
		images[image.Index] = image
		hasPreview = hasPreview || image.Preview != nil
	}
	if hasPreview {
		if _, err := AgentCompleteImages(`{"agent_storage":`+string(raw)+"}", task.UserID, task.TaskNo); err != nil {
			return nil, ErrAIDrawInvalid
		}
	}
	return images, nil
}

// Retries may add previews, never replace already checked output. An empty
// status-only callback is not evidence that the old originals disappeared.
func preserveDrawCheckpoint(task *AIDrawTask, in *AIDrawSettlement) error {
	if task.DispatchState != "uncertain" && in.Status != "uncertain" {
		return nil
	}
	if in.Status == "uncertain" {
		in.GeneratedCount = max(task.GeneratedCount, in.GeneratedCount)
		in.APICost = max(task.APICost.Int64, in.APICost)
	}
	var previous, incoming map[string]json.RawMessage
	var err error
	if task.ResultPayload.String != "" {
		previous, err = aiDrawJSONMap(task.ResultPayload.String)
		if err != nil {
			return ErrAIDrawConflict
		}
	}
	if len(in.ResultPayload) > 0 {
		incoming, err = aiDrawJSONMap(string(in.ResultPayload))
		if err != nil {
			return err
		}
	}
	if _, ok := incoming["agent_storage_before_completion"]; ok {
		return ErrAIDrawInvalid
	}
	prior, err := drawCheckpointImages(task, previous["agent_storage"])
	if err != nil {
		return ErrAIDrawConflict
	}
	next, err := drawCheckpointImages(task, incoming["agent_storage"])
	if err != nil {
		return err
	}
	if len(next) == 0 {
		if in.Status == "failed" {
			for _, img := range prior {
				if img.Preview != nil {
					return ErrAIDrawConflict
				}
			}
		}
		if _, ok := incoming["agent_storage"]; ok {
			delete(incoming, "agent_storage")
			in.ResultPayload, err = json.Marshal(incoming)
		}
		return err
	}
	for index, old := range prior {
		cur, exists := next[index]
		if old.Preview == nil && in.Status == "success" && (!exists || old.Raw != cur.Raw) {
			// Existing recovery can re-store a previously unfinished raw
			// image under another object key. Keep both private references.
			incoming["agent_storage_before_completion"] = previous["agent_storage"]
			continue
		}
		if !exists || old.Raw != cur.Raw ||
			old.Preview != nil && (cur.Preview == nil || *old.Preview != *cur.Preview || in.Status == "failed") ||
			old.Thumbnail != nil && (cur.Thumbnail == nil || *old.Thumbnail != *cur.Thumbnail) {
			return ErrAIDrawConflict
		}
	}
	if _, ok := incoming["agent_storage_before_completion"]; ok {
		in.ResultPayload, err = json.Marshal(incoming)
	}
	return err
}
