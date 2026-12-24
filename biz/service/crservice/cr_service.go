package crservice

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/yi-nology/git-manage-service/biz/dal/db"
	"github.com/yi-nology/git-manage-service/biz/model/api"
	"github.com/yi-nology/git-manage-service/biz/model/po"
	"github.com/yi-nology/git-manage-service/biz/service/provider_manager"
	servicePkg "github.com/yi-nology/git-manage-service/pkg/service"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

func CreateCR(ctx context.Context, req *api.CreateCRReq) (*api.CRDTO, error) {
	repo, p, owner, repoName, providerCfgID, err := resolveRepoProvider(req.RepoKey)
	if err != nil {
		return nil, err
	}
	cr, err := p.CreateCR(ctx, provider.CreateCROptions{
		Owner: owner, Repo: repoName, Title: req.Title, Description: req.Description,
		SourceBranch: req.SourceBranch, TargetBranch: req.TargetBranch,
		Labels: req.Labels, RemoveSourceBranch: req.RemoveSourceBranch,
	})
	if err != nil {
		return nil, err
	}
	localCR := platformCRToLocal(repo.ID, providerCfgID, cr)
	crDAO := db.NewChangeRequestDAO()
	if err := crDAO.Create(localCR); err != nil {
		log.Printf("Warning: failed to save CR locally: %v", err)
	}
	return toCRDTO(localCR), nil
}

func GetCR(ctx context.Context, repoKey string, crNumber int) (*api.CRDTO, error) {
	repo, err := servicePkg.GetRepoByKey(repoKey)
	if err != nil {
		return nil, err
	}
	crDAO := db.NewChangeRequestDAO()
	localCR, err := crDAO.FindByRepoAndNumber(repo.ID, crNumber)
	if err == nil {
		return toCRDTO(localCR), nil
	}
	_, p, owner, repoName, _, err := resolveRepoProvider(repoKey)
	if err != nil {
		return nil, err
	}
	cr, err := p.GetCR(ctx, owner, repoName, strconv.Itoa(crNumber))
	if err != nil {
		return nil, err
	}
	return platformCRToAPI(cr), nil
}

func ListCRs(ctx context.Context, repoKey, state, sourceBranch, targetBranch string, page, pageSize int) ([]api.CRDTO, int, error) {
	repo, err := servicePkg.GetRepoByKey(repoKey)
	if err != nil {
		return nil, 0, err
	}
	crDAO := db.NewChangeRequestDAO()
	localCRs, total, err := crDAO.FindByRepo(repo.ID, state, sourceBranch, targetBranch, page, pageSize)
	if err != nil {
		return nil, 0, err
	}
	dtos := make([]api.CRDTO, 0, len(localCRs))
	for i := range localCRs {
		dtos = append(dtos, *toCRDTO(&localCRs[i]))
	}
	return dtos, int(total), nil
}

func MergeCR(ctx context.Context, repoKey string, crNumber int, mergeMsg string, squash, removeBranch bool) (*api.CRDTO, error) {
	repo, p, owner, repoName, _, err := resolveRepoProvider(repoKey)
	if err != nil {
		return nil, err
	}
	cr, err := p.MergeCR(ctx, owner, repoName, strconv.Itoa(crNumber), provider.MergeCROptions{
		MergeCommitMessage: mergeMsg, Squash: squash, RemoveSourceBranch: removeBranch,
	})
	if err != nil {
		return nil, err
	}
	crDAO := db.NewChangeRequestDAO()
	localCR, dbErr := crDAO.FindByRepoAndNumber(repo.ID, crNumber)
	if dbErr == nil {
		now := time.Now()
		localCR.State = "merged"
		localCR.MergedAt = &now
		crDAO.Save(localCR)
	}
	return platformCRToAPI(cr), nil
}

func CloseCR(ctx context.Context, repoKey string, crNumber int) (*api.CRDTO, error) {
	repo, p, owner, repoName, _, err := resolveRepoProvider(repoKey)
	if err != nil {
		return nil, err
	}
	cr, err := p.CloseCR(ctx, owner, repoName, strconv.Itoa(crNumber))
	if err != nil {
		return nil, err
	}
	crDAO := db.NewChangeRequestDAO()
	localCR, dbErr := crDAO.FindByRepoAndNumber(repo.ID, crNumber)
	if dbErr == nil {
		now := time.Now()
		localCR.State = "closed"
		localCR.ClosedAt = &now
		crDAO.Save(localCR)
	}
	return platformCRToAPI(cr), nil
}

func SyncCRs(ctx context.Context, repoKey, state string) (int, error) {
	repo, p, owner, repoName, providerCfgID, err := resolveRepoProvider(repoKey)
	if err != nil {
		return 0, err
	}
	crs, _, err := p.ListCRs(ctx, provider.ListCROptions{
		Owner: owner, Repo: repoName, State: model.CRState(state), Page: 1, PerPage: 100,
	})
	if err != nil {
		return 0, err
	}

	crDAO := db.NewChangeRequestDAO()

	// Batch-load all existing CRs for this repo in ONE query (previously one
	// SELECT per incoming CR — 100 CRs = 100 lookups).
	existingCRs, err := crDAO.FindAllByRepo(repo.ID)
	if err != nil {
		return 0, err
	}
	existingByNumber := make(map[string]*po.ChangeRequest, len(existingCRs))
	for i := range existingCRs {
		existingByNumber[strconv.Itoa(existingCRs[i].CRNumber)] = &existingCRs[i]
	}

	synced := 0
	var toCreate []po.ChangeRequest
	for _, cr := range crs {
		if existing, ok := existingByNumber[cr.Number]; ok {
			existing.State = string(cr.State)
			existing.Title = cr.Title
			existing.Description = cr.Description
			existing.MergeStatus = cr.MergeStatus
			existing.Labels = cr.Labels
			existing.WebURL = cr.WebURL
			if cr.State == model.CRStateMerged {
				now := time.Now()
				existing.MergedAt = &now
			}
			if cr.State == model.CRStateClosed {
				now := time.Now()
				existing.ClosedAt = &now
			}
			crDAO.Save(existing)
			synced++
		} else {
			localCR := platformCRToLocal(repo.ID, providerCfgID, cr)
			// Dedupe within the same batch (platform pages can repeat a number)
			// and mark it so a later duplicate updates instead of re-inserting.
			existingByNumber[cr.Number] = localCR
			toCreate = append(toCreate, *localCR)
		}
	}

	// Insert new CRs individually so one bad row doesn't fail the whole sync
	// (restores the old per-CR failure tolerance the batch create removed).
	for i := range toCreate {
		if err := crDAO.Create(&toCreate[i]); err == nil {
			synced++
		}
	}

	return synced, nil
}

func resolveRepoProvider(repoKey string) (*po.Repo, provider.Provider, string, string, uint, error) {
	repo, err := servicePkg.GetRepoByKey(repoKey)
	if err != nil {
		return nil, nil, "", "", 0, err
	}

	bindingDAO := db.NewRepoProviderBindingDAO()
	b, err := bindingDAO.FindPrimaryByRepoID(repo.ID)
	if err == nil && b != nil {
		p, err := provider_manager.GetManager().GetProvider(b.ProviderConfigID)
		if err != nil {
			return nil, nil, "", "", 0, err
		}
		return repo, p, b.PlatformOwner, b.PlatformRepo, b.ProviderConfigID, nil
	}

	if repo.ProviderConfigID == 0 {
		return nil, nil, "", "", 0, fmt.Errorf("repo %s has no provider configured", repoKey)
	}
	p, err := provider_manager.GetManager().GetProvider(repo.ProviderConfigID)
	if err != nil {
		return nil, nil, "", "", 0, err
	}
	owner := repo.PlatformOwner
	repoName := repo.PlatformRepo
	if owner == "" || repoName == "" {
		return nil, nil, "", "", 0, fmt.Errorf("repo %s missing platform owner/repo info", repoKey)
	}
	return repo, p, owner, repoName, repo.ProviderConfigID, nil
}

func platformCRToLocal(repoID, providerConfigID uint, cr *model.ChangeRequest) *po.ChangeRequest {
	var labels []string
	if cr.Labels != nil {
		labels = cr.Labels
	}
	authorName := ""
	authorUsername := ""
	if cr.Author != nil {
		authorName = cr.Author.Name
		authorUsername = cr.Author.Username
	}
	crNumber, _ := strconv.Atoi(cr.Number)
	return &po.ChangeRequest{
		RepoID:           repoID,
		ProviderConfigID: providerConfigID,
		PlatformCRID:     cr.ID,
		CRNumber:         crNumber,
		Title:            cr.Title,
		Description:      cr.Description,
		State:            string(cr.State),
		SourceBranch:     cr.SourceBranch,
		TargetBranch:     cr.TargetBranch,
		AuthorName:       authorName,
		AuthorUsername:   authorUsername,
		WebURL:           cr.WebURL,
		MergeStatus:      cr.MergeStatus,
		Labels:           labels,
	}
}

func platformCRToAPI(cr *model.ChangeRequest) *api.CRDTO {
	crNumber, _ := strconv.Atoi(cr.Number)
	return &api.CRDTO{
		CRNumber:       crNumber,
		Title:          cr.Title,
		Description:    cr.Description,
		State:          string(cr.State),
		SourceBranch:   cr.SourceBranch,
		TargetBranch:   cr.TargetBranch,
		AuthorName:     cr.Author.Name,
		AuthorUsername: cr.Author.Username,
		WebURL:         cr.WebURL,
		MergeStatus:    cr.MergeStatus,
		Labels:         cr.Labels,
		CreatedAt:      cr.CreatedAt,
		UpdatedAt:      cr.UpdatedAt,
	}
}

func toCRDTO(cr *po.ChangeRequest) *api.CRDTO {
	return &api.CRDTO{
		ID:             cr.ID,
		RepoID:         cr.RepoID,
		ProviderID:     cr.ProviderConfigID,
		CRNumber:       cr.CRNumber,
		Title:          cr.Title,
		Description:    cr.Description,
		State:          cr.State,
		SourceBranch:   cr.SourceBranch,
		TargetBranch:   cr.TargetBranch,
		AuthorName:     cr.AuthorName,
		AuthorUsername: cr.AuthorUsername,
		WebURL:         cr.WebURL,
		MergeStatus:    cr.MergeStatus,
		Labels:         cr.Labels,
		CreatedAt:      cr.CreatedAt,
		UpdatedAt:      cr.UpdatedAt,
		MergedAt:       cr.MergedAt,
	}
}

func resolveProvider(providerID uint) (provider.Provider, error) {
	p, err := provider_manager.GetManager().GetProvider(providerID)
	if err != nil {
		return nil, fmt.Errorf("provider not found: %w", err)
	}
	return p, nil
}

func ListCRsByProvider(ctx context.Context, providerIDStr, owner, repoName, state string, page, perPage int) ([]api.CRDTO, int, error) {
	providerID := uint(0)
	fmt.Sscanf(providerIDStr, "%d", &providerID)
	p, err := resolveProvider(providerID)
	if err != nil {
		return nil, 0, err
	}
	crs, total, err := p.ListCRs(ctx, provider.ListCROptions{
		Owner: owner, Repo: repoName, State: model.CRState(state), Page: page, PerPage: perPage,
	})
	if err != nil {
		return nil, 0, err
	}
	dtos := make([]api.CRDTO, 0, len(crs))
	for _, cr := range crs {
		dtos = append(dtos, *platformCRToAPI(cr))
	}
	// v0.99.7 起 total 为 *int：平台未报告总数时为 nil，回退到本页条数
	// 供前端分页兜底
	if total == nil {
		n := len(dtos)
		total = &n
	}
	return dtos, *total, nil
}

func CreateCRByProvider(ctx context.Context, req *api.CreateCRByProviderReq) (*api.CRDTO, error) {
	p, err := resolveProvider(req.ProviderID)
	if err != nil {
		return nil, err
	}
	cr, err := p.CreateCR(ctx, provider.CreateCROptions{
		Owner: req.Owner, Repo: req.Repo, Title: req.Title, Description: req.Description,
		SourceBranch: req.SourceBranch, TargetBranch: req.TargetBranch,
		Labels: req.Labels, RemoveSourceBranch: req.RemoveSourceBranch,
	})
	if err != nil {
		return nil, err
	}
	return platformCRToAPI(cr), nil
}

func MergeCRByProvider(ctx context.Context, providerID uint, owner, repoName string, crNumber int, mergeMsg string, squash, removeBranch bool) (*api.CRDTO, error) {
	p, err := resolveProvider(providerID)
	if err != nil {
		return nil, err
	}
	cr, err := p.MergeCR(ctx, owner, repoName, strconv.Itoa(crNumber), provider.MergeCROptions{
		MergeCommitMessage: mergeMsg, Squash: squash, RemoveSourceBranch: removeBranch,
	})
	if err != nil {
		return nil, err
	}
	return platformCRToAPI(cr), nil
}

func CloseCRByProvider(ctx context.Context, providerID uint, owner, repoName string, crNumber int) (*api.CRDTO, error) {
	p, err := resolveProvider(providerID)
	if err != nil {
		return nil, err
	}
	cr, err := p.CloseCR(ctx, owner, repoName, strconv.Itoa(crNumber))
	if err != nil {
		return nil, err
	}
	return platformCRToAPI(cr), nil
}
