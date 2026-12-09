package http

import (
	"context"
	"errors"
	"testing"

	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/chunker"
	"university-chatbot/backend/internal/infrastructure/parser"
)

type atomicFakeStore struct {
	nextVer         int
	stagedVersion   int
	activatedVer    int
	rolledBackVer   int
	deletedDocIDs   []string
	failStage       bool
	failActivate    bool
	activeChunks    map[string]int
}

func (s *atomicFakeStore) EnsureCollection(context.Context) error                    { return nil }
func (s *atomicFakeStore) UpsertChunks(context.Context, []domain.Chunk) error        { return nil }
func (s *atomicFakeStore) HybridSearch(context.Context, string, int) ([]domain.SearchResult, error) {
	return nil, nil
}
func (s *atomicFakeStore) DeleteByDocumentID(_ context.Context, id string) error {
	s.deletedDocIDs = append(s.deletedDocIDs, id)
	return nil
}
func (s *atomicFakeStore) Ping(context.Context) error                                { return nil }
func (s *atomicFakeStore) RenameDocumentPayload(context.Context, string, string) error { return nil }
func (s *atomicFakeStore) DenseSearch(context.Context, string, int) ([]domain.SearchResult, error) {
	return nil, nil
}
func (s *atomicFakeStore) LexicalSearch(context.Context, string, int) ([]domain.SearchResult, error) {
	return nil, nil
}
func (s *atomicFakeStore) HybridSearchRRF(context.Context, string, int) ([]domain.SearchResult, error) {
	return nil, nil
}
func (s *atomicFakeStore) GetParentBlocksByIDs(context.Context, []string) ([]domain.ParentBlock, error) {
	return nil, nil
}
func (s *atomicFakeStore) GetChunksByTableID(context.Context, string, int, string) ([]domain.Chunk, error) {
	return nil, nil
}
func (s *atomicFakeStore) GetNeighborChunks(context.Context, string, int, int, int, string) ([]domain.Chunk, error) {
	return nil, nil
}
func (s *atomicFakeStore) NextDocumentVersion(context.Context, string) (int, error) {
	if s.nextVer <= 0 {
		return 2, nil
	}
	return s.nextVer, nil
}
func (s *atomicFakeStore) StageDocumentVersion(_ context.Context, _ string, _ string, ver int, chunks []domain.Chunk, _ []domain.ParentBlock, _ string) error {
	if s.failStage {
		return errors.New("embedding service 401")
	}
	s.stagedVersion = ver
	return nil
}
func (s *atomicFakeStore) ActivateDocumentVersion(_ context.Context, docID string, ver int, _ bool) error {
	if s.failActivate {
		return errors.New("db serialization conflict")
	}
	s.activatedVer = ver
	if s.activeChunks == nil {
		s.activeChunks = make(map[string]int)
	}
	s.activeChunks[docID] = ver
	return nil
}
func (s *atomicFakeStore) RollbackDocumentVersion(_ context.Context, _ string, ver int, _ string) error {
	s.rolledBackVer = ver
	return nil
}

func TestIndexDocumentAtomic_PreservesExistingVersionOnFailureAndSwapsOnSuccess(t *testing.T) {
	// Scenario 1: Staging fails (e.g. embedding 401) -> v1 remains active, zero DeleteByDocumentID called.
	failStageStore := &atomicFakeStore{
		nextVer:      2,
		failStage:    true,
		activeChunks: map[string]int{"doc-1": 1},
	}
	ihFail := NewIndexHandlerFull(context.Background(), failStageStore, chunker.NewChunker(), parser.NewPDFExtractor(), nil, nil, nil, nil)
	_, err := ihFail.indexDocumentAtomic(context.Background(), "doc-1", "spec.pdf", "doc", "uk", "# Title\nValid paragraph content for indexing.")
	if err == nil {
		t.Fatal("expected staging error")
	}
	if len(failStageStore.deletedDocIDs) != 0 {
		t.Fatalf("atomic reindex must NEVER delete active chunks on failure, deleted: %v", failStageStore.deletedDocIDs)
	}
	if failStageStore.activeChunks["doc-1"] != 1 {
		t.Errorf("expected previous active version 1 preserved on failure, got %d", failStageStore.activeChunks["doc-1"])
	}

	// Scenario 2: Activation fails -> RollbackDocumentVersion called on candidate v2 while v1 stays active.
	failActStore := &atomicFakeStore{
		nextVer:      2,
		failActivate: true,
		activeChunks: map[string]int{"doc-1": 1},
	}
	ihActFail := NewIndexHandlerFull(context.Background(), failActStore, chunker.NewChunker(), parser.NewPDFExtractor(), nil, nil, nil, nil)
	_, err = ihActFail.indexDocumentAtomic(context.Background(), "doc-1", "spec.pdf", "doc", "uk", "# Title\nValid paragraph content for indexing.")
	if err == nil {
		t.Fatal("expected activation error")
	}
	if failActStore.rolledBackVer != 2 || failActStore.activeChunks["doc-1"] != 1 {
		t.Errorf("expected rollback of candidate v2 and preservation of v1, got rolledBack=%d active=%d", failActStore.rolledBackVer, failActStore.activeChunks["doc-1"])
	}

	// Scenario 3: Happy path -> v2 staged, activated, activeChunks flipped to 2.
	okStore := &atomicFakeStore{
		nextVer:      2,
		activeChunks: map[string]int{"doc-1": 1},
	}
	ihOK := NewIndexHandlerFull(context.Background(), okStore, chunker.NewChunker(), parser.NewPDFExtractor(), nil, nil, nil, nil)
	cnt, err := ihOK.indexDocumentAtomic(context.Background(), "doc-1", "spec.pdf", "doc", "uk", "# Title\nValid paragraph content for indexing.")
	if err != nil {
		t.Fatalf("unexpected error on clean atomic swap: %v", err)
	}
	if cnt == 0 || okStore.stagedVersion != 2 || okStore.activatedVer != 2 || okStore.activeChunks["doc-1"] != 2 {
		t.Errorf("unexpected atomic swap state: count=%d staged=%d activated=%d activeMap=%v", cnt, okStore.stagedVersion, okStore.activatedVer, okStore.activeChunks)
	}
}
