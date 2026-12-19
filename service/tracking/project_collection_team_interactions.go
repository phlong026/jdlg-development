package tracking

import (
	"context"
	"fmt"
)

// TeamCollectionNoteRef addresses the exact entry through which a colleague reads a note.
type TeamCollectionNoteRef struct {
	RootID    string
	FolderID  string
	ContentID string
	Version   int
}

func (s *Service) teamInteractionResolver(ctx context.Context, scope Scope, ref TeamCollectionNoteRef) contentInteractionResolver {
	return func(r Repository) (Content, string, error) {
		note, organization, err := s.teamNoteInFolder(ctx, r, scope, ref.RootID, ref.FolderID, ref.ContentID, ref.Version)
		if err != nil {
			return Content{}, "", err
		}
		// Sibling references in the same shared root have one conversation.
		// A different organization or the public reader cannot resolve this key.
		target := hash(fmt.Sprintf("team-note\x00%d\x00%s\x00%s", organization, ref.RootID, contentKey(ref.ContentID, ref.Version)))
		return note, target, nil
	}
}

func (s *Service) TeamNoteInteractions(ctx context.Context, scope Scope, ref TeamCollectionNoteRef, cursor string, limit int) (ContentInteractions, error) {
	return s.contentInteractions(ctx, s.teamInteractionResolver(ctx, scope, ref), scope.Actor, cursor, limit)
}

func (s *Service) SetTeamNoteLike(ctx context.Context, scope Scope, ref TeamCollectionNoteRef, active bool) (int, error) {
	return s.setContentReaction(ctx, s.teamInteractionResolver(ctx, scope, ref), scope.Actor, contentLikeKind, active)
}

func (s *Service) SetTeamNoteFavorite(ctx context.Context, scope Scope, ref TeamCollectionNoteRef, active bool) (int, error) {
	return s.setContentReaction(ctx, s.teamInteractionResolver(ctx, scope, ref), scope.Actor, contentFavoriteKind, active)
}

func (s *Service) AddTeamNoteComment(ctx context.Context, scope Scope, ref TeamCollectionNoteRef, text string) (ContentComment, error) {
	return s.AddTeamNoteReply(ctx, scope, ref, "", text)
}

func (s *Service) AddTeamNoteReply(ctx context.Context, scope Scope, ref TeamCollectionNoteRef, parentID, text string) (ContentComment, error) {
	return s.addContentComment(ctx, s.teamInteractionResolver(ctx, scope, ref), scope.Actor, parentID, text)
}

func (s *Service) SetTeamNoteCommentLike(ctx context.Context, scope Scope, ref TeamCollectionNoteRef, commentID string, active bool) (int, error) {
	return s.setCommentLike(ctx, s.teamInteractionResolver(ctx, scope, ref), scope.Actor, commentID, active)
}

func (s *Service) DeleteTeamNoteComment(ctx context.Context, scope Scope, ref TeamCollectionNoteRef, commentID string) error {
	return s.deleteContentComment(ctx, s.teamInteractionResolver(ctx, scope, ref), scope.Actor, commentID)
}
