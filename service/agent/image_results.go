package agent

import (
	"context"
	"encoding/json"
	"errors"

	"service/model"
)

// recordImageResults appends the completed images to the conversation's plan
// section so a later build_document can lay them out. The tool only stores
// artifact summaries (opaque ids), never object keys or provider URLs.
func recordImageResults(ctx context.Context, in ToolInvocation, images []model.AgentArtifactSummary, purpose, stepName string) error {
	if in.Tasks == nil || len(images) == 0 {
		return nil
	}
	type planImage struct {
		ArtifactID string `json:"artifact_id"`
		Purpose    string `json:"purpose,omitempty"`
		StepName   string `json:"step_name,omitempty"`
	}
	_, err := in.Tasks.Update(ctx, in.TaskClaim, func(state *model.AgentTaskState) error {
		plan := struct {
			Sources []readDocumentSource `json:"sources,omitempty"`
			Pages   []json.RawMessage    `json:"pages,omitempty"`
			Images  []planImage          `json:"images"`
		}{}
		if len(state.Plan) > 0 && json.Unmarshal(state.Plan, &plan) != nil {
			return errors.New("invalid plan section")
		}
		for _, image := range images {
			duplicate := false
			for _, existing := range plan.Images {
				if existing.ArtifactID == image.ArtifactID {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
			plan.Images = append(plan.Images, planImage{ArtifactID: image.ArtifactID, Purpose: purpose, StepName: stepName})
		}
		encoded, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		state.Plan = encoded
		return nil
	})
	return err
}
