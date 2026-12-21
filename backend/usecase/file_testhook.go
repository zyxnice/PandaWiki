package usecase

// SetKnowledgeBaseLookupForTest replaces the knowledge base lookup used to
// validate crawler upload paths. Intended for tests in other packages.
func SetKnowledgeBaseLookupForTest(u *FileUsecase, lookup knowledgeBaseLookup) {
	u.kbRepo = lookup
}
