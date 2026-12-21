// 设计用例输入：Tool 草稿创建与保存的可编辑字段。
// 只依赖 domain 与标准库，不引入 adapter/传输层类型。

package design

import "github.com/api2mcp/gateway/internal/domain"

// DraftCreateInput starts a new Tool draft from one imported Operation
// (REQ-0204 FR-0204-1/2/3). TargetServerID, Name, SourceOperationID and
// SourceSpecVersionID are required; the draft always starts in Status=Draft.
// InputSchema is optional at creation and is copied into the draft when set.
type DraftCreateInput struct {
	TargetServerID      string
	Name                string
	Description         string
	SourceOperationID   string
	SourceSpecVersionID string
	InputSchema         domain.JSONSchemaObject
}

// DraftSaveInput edits the editable fields of an existing Tool draft
// (REQ-0204 FR-0204-2/4/5). Status is deliberately absent: publishing and
// disabling are owned by REQ-0208 and Save never changes Status. An empty
// TargetServerID keeps the draft's current target server; a non-empty value
// moves the draft and re-checks name uniqueness on the new target server.
type DraftSaveInput struct {
	ID             string
	TargetServerID string
	Name           string
	Description    string
}
