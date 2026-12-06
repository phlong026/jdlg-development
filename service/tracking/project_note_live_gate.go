package tracking

import "os"

const ProjectNoteLiveSharingEnv = "TRACKING_PROJECT_NOTE_LIVE_ENABLED"

func ProjectNoteLiveSharingValue(enabled bool) *bool {
	return &enabled
}

func (s *Service) projectNoteLiveSharingEnabled() bool {
	return s.Config.ProjectNoteLiveSharing == nil || *s.Config.ProjectNoteLiveSharing
}

func (s *Service) projectNoteRequireLiveSharingEnabled() error {
	if s.projectNoteLiveSharingEnabled() {
		return nil
	}
	return fail(403, "实时分享未开放")
}

func (s *Service) projectNoteRequireLiveInteraction(storedShare projectNoteShareRecord) error {
	if !storedShare.Live || s.projectNoteLiveSharingEnabled() {
		return nil
	}
	return fail(503, "实时链接互动暂不可用，请等待恢复后重新打开")
}

func LoadConfigProjectNoteLiveSharing() *bool {
	return ProjectNoteLiveSharingValue(os.Getenv(ProjectNoteLiveSharingEnv) == "true")
}
