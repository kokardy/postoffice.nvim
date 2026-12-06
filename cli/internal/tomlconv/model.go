package tomlconv

// KVEntry はキー・値および disabled コメント状態を保持する。
type KVEntry struct {
	Key      string
	Value    string
	Disabled bool
}

// Auth は TOML 上の認証設定を表す。
type Auth struct {
	Type   string
	Params map[string]string
}

// Scripts は prerequest / test スクリプトを表す。
type Scripts struct {
	PreRequest string
	Test       string
}

// FormField は formdata モードの 1 フィールドを表す。
type FormField struct {
	Key         string
	Value       string
	File        string
	ContentType string
	Disabled    bool
}

// Body はリクエストボディを表す（簡潔記法と [request.body] サブテーブルを統一表現）。
type Body struct {
	Mode       string // raw, urlencoded, formdata, graphql, file
	Raw        string
	Language   string // body_type または raw language
	URLEncoded []KVEntry
	FormData   []FormField
	Query      string // graphql query
	Variables  string // graphql variables
	Src        string // file src
}

// CollectionMeta は [collection] セクションを表す。
type CollectionMeta struct {
	Name        string
	Description string
	Version     string
	Variables   []KVEntry
	Auth        *Auth
	Scripts     *Scripts
}

// Folder は [[folder]] セクションを表す。
type Folder struct {
	Path        string
	ID          string
	Description string
	Variables   []KVEntry
	Auth        *Auth
	Scripts     *Scripts
}

// Request は [[request]] セクションを表す。
type Request struct {
	ID            string
	Name          string
	Folder        string
	Description   string
	Method        string
	URL           string
	Headers       []KVEntry
	Query         []KVEntry
	PathVariables []KVEntry
	Auth          *Auth
	Scripts       *Scripts
	Body          *Body
	HasBody       bool
}

// Document は TOML ファイル全体の内部表現。
type Document struct {
	Collection CollectionMeta
	Folders    []Folder
	Requests   []Request
}
