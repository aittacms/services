package media

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

func (s *Service) CreateFolder(ctx context.Context, principal Principal, req CreateFolderRequest) (MediaFolder, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || strings.ContainsAny(name, `/\`) {
		return MediaFolder{}, fmt.Errorf("%w: folder name is invalid", ErrValidationFailed)
	}
	parentID := strings.TrimSpace(req.ParentID)
	parentPath := ""
	if parentID != "" {
		if _, err := uuid.Parse(parentID); err != nil {
			return MediaFolder{}, fmt.Errorf("%w: invalid parentId", ErrInvalidArgument)
		}
		parent, err := s.repo.GetFolder(ctx, parentID, false)
		if err != nil {
			return MediaFolder{}, ErrFolderNotFound
		}
		parentPath = parent.Path
	}
	now := s.now()
	folder := MediaFolder{
		ID:        s.newID(),
		Owner:     principal.Owner,
		ParentID:  parentID,
		Name:      name,
		Path:      strings.TrimRight(parentPath, "/") + "/" + name,
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	return s.repo.CreateFolder(ctx, folder, principal.EffectiveActor())
}

func (s *Service) GetFolder(ctx context.Context, principal Principal, folderID string) (MediaFolder, error) {
	if _, err := uuid.Parse(folderID); err != nil {
		return MediaFolder{}, ErrFolderNotFound
	}
	folder, err := s.repo.GetFolder(ctx, folderID, false)
	if err != nil {
		return MediaFolder{}, err
	}
	if !checkOwnerAccess(principal, folder.Owner) {
		return MediaFolder{}, ErrFolderNotFound
	}
	return folder, nil
}

func (s *Service) ListFolders(ctx context.Context, _ Principal, req ListFoldersRequest) (ListFoldersResponse, error) {
	if req.ParentID != "" {
		if _, err := uuid.Parse(req.ParentID); err != nil {
			return ListFoldersResponse{}, fmt.Errorf("%w: invalid parentId", ErrInvalidArgument)
		}
	}
	if req.Limit <= 0 {
		req.Limit = 50
	} else if req.Limit > 100 {
		req.Limit = 100
	}
	return s.repo.ListFolders(ctx, req, false)
}

func (s *Service) GetFolderTree(ctx context.Context, _ Principal) ([]FolderTreeNode, error) {
	all, err := s.repo.ListAllActiveFolders(ctx)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]*FolderTreeNode, len(all))
	order := make([]string, 0, len(all))
	for _, f := range all {
		copyFolder := f
		nodes[f.ID] = &FolderTreeNode{MediaFolder: copyFolder, Children: []FolderTreeNode{}}
		order = append(order, f.ID)
	}
	var build func(parentID string) []FolderTreeNode
	build = func(parentID string) []FolderTreeNode {
		out := []FolderTreeNode{}
		for _, id := range order {
			n := nodes[id]
			if n.ParentID == parentID {
				child := *n
				child.Children = build(n.ID)
				out = append(out, child)
			}
		}
		return out
	}
	return build(""), nil
}

func (s *Service) UpdateFolder(ctx context.Context, principal Principal, folderID string, req UpdateFolderRequest) (MediaFolder, error) {
	if _, err := uuid.Parse(folderID); err != nil {
		return MediaFolder{}, ErrFolderNotFound
	}
	existing, err := s.repo.GetFolder(ctx, folderID, false)
	if err != nil {
		return MediaFolder{}, err
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return MediaFolder{}, ErrFolderNotFound
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" || strings.ContainsAny(trimmed, `/\`) {
			return MediaFolder{}, fmt.Errorf("%w: folder name is invalid", ErrValidationFailed)
		}
		req.Name = &trimmed
	}
	if req.ParentID != nil {
		trimmed := strings.TrimSpace(*req.ParentID)
		if trimmed != "" {
			if trimmed == folderID {
				return MediaFolder{}, ErrFolderCycle
			}
			if _, err := uuid.Parse(trimmed); err != nil {
				return MediaFolder{}, fmt.Errorf("%w: invalid parentId", ErrInvalidArgument)
			}
			if _, err := s.repo.GetFolder(ctx, trimmed, false); err != nil {
				return MediaFolder{}, ErrFolderNotFound
			}
		}
		req.ParentID = &trimmed
	}
	return s.repo.UpdateFolder(ctx, folderID, req, principal.EffectiveActor(), s.now())
}

func (s *Service) DeleteFolder(ctx context.Context, principal Principal, folderID string, expectedVersion *int64) error {
	if _, err := uuid.Parse(folderID); err != nil {
		return ErrFolderNotFound
	}
	existing, err := s.repo.GetFolder(ctx, folderID, false)
	if err != nil {
		return err
	}
	if !checkOwnerAccess(principal, existing.Owner) {
		return ErrFolderNotFound
	}
	return s.repo.SoftDeleteFolder(ctx, folderID, expectedVersion, principal.EffectiveActor(), s.now())
}
