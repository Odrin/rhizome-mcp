package cli

import "embed"

//go:embed board_ui/src/styles/tokens.css
//go:embed board_assets/board.css
//go:embed board_assets/board_live.js
//go:embed board_assets/board_search.js
//go:embed board_assets/board_sections.tmpl
//go:embed board_assets/board_served_page.tmpl
//go:embed board_assets/board_static_page.tmpl
//go:embed board_assets/issue_detail_page.tmpl
//go:embed board_assets/theme.tmpl
//go:embed board_ui/templates/shell.tmpl
//go:embed board_ui/dist/board.js
//go:embed board_ui/dist/board.css
//go:embed board_ui/dist/snapshot.css
var boardAssetsFS embed.FS

var (
	boardHTMLStyle         = mustReadBoardAsset("board_ui/src/styles/tokens.css") + "\n" + mustReadBoardAsset("board_assets/board.css")
	boardSnapshotStyle     = mustReadBoardAsset("board_ui/dist/snapshot.css")
	boardLiveRefreshScript = mustReadBoardAsset("board_assets/board_live.js")
	boardSearchScript      = mustReadBoardAsset("board_assets/board_search.js")
	boardPreviewStyle      = mustReadBoardAsset("board_ui/dist/board.css")
	boardPreviewScript     = mustReadBoardAsset("board_ui/dist/board.js")
)

func mustReadBoardAsset(path string) string {
	contents, err := boardAssetsFS.ReadFile(path)
	if err != nil {
		panic(err)
	}
	return string(contents)
}
