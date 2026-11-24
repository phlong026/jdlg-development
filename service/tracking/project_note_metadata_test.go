package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

type projectMetadataLengthCase struct {
	Name   string `json:"name"`
	Text   string `json:"text"`
	Repeat int    `json:"repeat"`
	Suffix string `json:"suffix"`
	Units  int    `json:"units"`
}

func TestProjectMetadataUTF16Contract(t *testing.T) {
	// The mini-program behavioral tests read this exact fixture as well.
	data, err := os.ReadFile("testdata/project_metadata_lengths.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []projectMetadataLengthCase
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, field := range []struct {
		name, label string
		limit       int
	}{{"name", "项目名称", 100}, {"location", "项目地点", 200}, {"style", "建筑风格", 100}} {
		for _, tc := range cases {
			t.Run(field.name+"/"+tc.Name, func(t *testing.T) {
				ctx := context.Background()
				s, scope, _ := projectNoteFixture(t)
				value := strings.Repeat(tc.Text, tc.Repeat) + tc.Suffix
				if got := projectNoteMetadataLength(value); got != tc.Units {
					t.Fatalf("UTF-16 length = %d, want %d", got, tc.Units)
				}
				input := ProjectNoteProjectInput{Name: "项目", Owner: "owner-a"}
				switch field.name {
				case "name":
					input.Name = value
				case "location":
					input.Location = value
				case "style":
					input.Style = value
				}
				created, createErr := s.ProjectNoteCreateProject(ctx, scope, input)
				valid := tc.Units <= field.limit
				if valid && (createErr != nil || created.Name != input.Name || created.Location != input.Location || created.Style != input.Style) {
					t.Fatalf("valid Unicode create = %#v %v", created, createErr)
				}
				if !valid {
					requireMetadataError(t, createErr, field.label)
					if count := creationCount(t, s, projectNoteProjectKind); count != 0 {
						t.Fatalf("invalid create persisted %d projects", count)
					}
				}
				base, err := s.ProjectNoteCreateProject(ctx, scope, ProjectNoteProjectInput{Name: "原项目", Owner: "owner-a"})
				if err != nil {
					t.Fatal(err)
				}
				patch := ProjectNoteProjectUpdate{ExpectedRevision: base.Revision}
				switch field.name {
				case "name":
					patch.Name = &value
				case "location":
					patch.Location = &value
				case "style":
					patch.Style = &value
				}
				updated, updateErr := s.ProjectNoteUpdateProject(ctx, scope, base.ID, patch)
				if valid {
					if updateErr != nil || updated.Revision != base.Revision+1 {
						t.Fatalf("valid Unicode update = %#v %v", updated, updateErr)
					}
				} else {
					requireMetadataError(t, updateErr, field.label)
					current, err := s.ProjectNoteGetProject(ctx, scope, base.ID)
					if err != nil || current.Revision != base.Revision || current.Name != base.Name || current.Location != base.Location || current.Style != base.Style {
						t.Fatalf("invalid Unicode update mutated project: %#v %v", current, err)
					}
				}
			})
		}
	}
}

func requireMetadataError(t *testing.T, err error, label string) {
	t.Helper()
	var apiError *Error
	if !errors.As(err, &apiError) || apiError.Status != 400 || !strings.Contains(apiError.Message, label) {
		t.Fatalf("error = %v; want 400 with field %q", err, label)
	}
}

func TestProjectMetadataKeepsRequiredAndNumericBounds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input ProjectNoteProjectInput
		label string
	}{
		{"blank-name", ProjectNoteProjectInput{Name: "  ", Owner: "owner-a"}, "项目名称"},
		{"negative-area", ProjectNoteProjectInput{Name: "项目", Owner: "owner-a", BuildingArea: -1}, "建筑面积"},
		{"large-area", ProjectNoteProjectInput{Name: "项目", Owner: "owner-a", BuildingArea: 10000001}, "建筑面积"},
		{"negative-floors", ProjectNoteProjectInput{Name: "项目", Owner: "owner-a", Floors: -1}, "层数"},
		{"large-floors", ProjectNoteProjectInput{Name: "项目", Owner: "owner-a", Floors: 1001}, "层数"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, scope, _ := projectNoteFixture(t)
			_, err := s.ProjectNoteCreateProject(context.Background(), scope, tc.input)
			requireMetadataError(t, err, tc.label)
		})
	}
}
