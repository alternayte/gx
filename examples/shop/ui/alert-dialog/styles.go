package alertdialog

// Size is the width of an alert dialog.
type Size string

// The sizes of alertdialog.AlertDialog.
const (
	Md Size = "default"
	Sm Size = "sm"
)

// size returns the data-size value; a zero value is Md.
func (p AlertDialogProps) size() string {
	if p.Size == "" {
		return string(Md)
	}
	return string(p.Size)
}

// cancel returns the label of the cancel button; a zero value is Cancel.
func (p AlertDialogProps) cancel() string {
	if p.Cancel == "" {
		return "Cancel"
	}
	return p.Cancel
}

// titleID returns the id of the title, which names the dialog.
func (p AlertDialogProps) titleID() string { return p.Id + "-title" }

// descriptionID returns the id of the description, which describes the
// dialog; with no description it is empty, and the dialog has no
// aria-describedby.
func (p AlertDialogProps) descriptionID() string {
	if p.Description == "" {
		return ""
	}
	return p.Id + "-description"
}
