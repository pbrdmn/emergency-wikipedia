package model

// Edition describes one offline corpus in the database.
type Edition struct {
	ID           int64
	Name         string
	Language     string
	Source       string
	SourceRef    string
	SnapshotAt   string
	CreatedAt    string
	Status       string
	ArticleCount int
	Params       string
}

// Article is the normalized, locally stored form of a Wikipedia article.
type Article struct {
	ID              int64
	EditionID       int64
	PageID          int64
	Title           string
	Slug            string
	RevisionID      int64
	RevisionAt      string
	SourceURL       string
	HTML            string
	Text            string
	Summary         string
	WordCount       int
	Rank            int
	Views           int64
	FetchedAt       string
	Image           []byte
	ImageMIME       string
	ImageAlt        string
	ImageSource     string
	ImageAuthor     string
	ImageLicense    string
	ImageLicenseURL string
	Bookmarked      bool
	Active          bool
}

// Link is one outbound link extracted from an article.
type Link struct {
	TargetTitle string
	TargetSlug  string
	TargetID    int64
	Anchor      string
	Ordinal     int
}

// SearchResult is a single full-text search hit.
type SearchResult struct {
	ID        int64
	Title     string
	Slug      string
	Snippet   string
	WordCount int
}

// Backlink is the reverse side of an article link.
type Backlink struct {
	ID    int64
	Title string
	Slug  string
}

// Stats summarizes the local library.
type Stats struct {
	Edition      Edition
	Articles     int
	Links        int
	Resolved     int
	Bookmarks    int
	Words        int
	DBBytes      int64
	FTSAvailable bool
}

// SearchCandidate is a remote search hit returned by the Wikimedia API.
type SearchCandidate struct {
	Title   string `json:"title"`
	PageID  int64  `json:"pageid"`
	Snippet string `json:"snippet"`
}

// Job describes a background ingestion job.
type Job struct {
	ID        int64
	EditionID int64
	Kind      string
	SourceID  int64
	Status    string
	Total     int
	Done      int
	Failed    int
	Error     string
	Payload   string
	CreatedAt string
	UpdatedAt string
}

// BookmarkFolder is a node in the hierarchical bookmark tree. ParentID 0
// refers to the tree root, where loose bookmarks are stored.
type BookmarkFolder struct {
	ID        int64
	ParentID  int64
	Name      string
	Position  int
	CreatedAt string
}
