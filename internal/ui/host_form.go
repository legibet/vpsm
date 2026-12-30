package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	textinput "charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"vpsm/internal/model"
	"vpsm/internal/secret"
)

type CreateHostInput struct {
	Alias         string
	DisplayName   string
	HostName      string
	User          string
	Port          int
	ProxyJump     string
	ProxyCommand  string
	ForwardAgent  string
	LocalForward  string
	RemoteForward string
	IdentityFile  string
	Password      string
	Passphrase    string
}

type UpdateHostInput struct {
	Alias           string // original alias (lookup key)
	NewAlias        string // when different from Alias, rename is requested
	DisplayName     string
	HostName        string
	User            string
	Port            int
	ProxyJump       string
	ProxyCommand    string
	ForwardAgent    string
	LocalForward    string
	RemoteForward   string
	IdentityFile    string
	Password        string
	Passphrase      string
	ClearPassword   bool
	ClearPassphrase bool
}

type hostFormAction int

const (
	hostFormNone hostFormAction = iota
	hostFormSave
	hostFormCancel
)

const (
	fieldAlias = iota
	fieldDisplayName
	fieldHostName
	fieldUser
	fieldPort
	fieldProxyJump
	fieldProxyCommand
	fieldForwardAgent
	fieldLocalForward
	fieldRemoteForward
	fieldIdentityFile
	fieldPassword
	fieldPassphrase
	fieldCount
)

// hostFormFocusOrder defines the Tab traversal order to match the visual layout
// (Basic -> Auth -> Network).
var hostFormFocusOrder = []int{
	fieldAlias, fieldDisplayName, fieldHostName, fieldUser, fieldPort,
	fieldIdentityFile, fieldPassword, fieldPassphrase,
	fieldProxyJump, fieldProxyCommand, fieldForwardAgent, fieldLocalForward, fieldRemoteForward,
}

// hostFormReadOnlyForOverlay lists fields that cannot be overridden via overlay.
// Alias: system hosts cannot be renamed through vpsm.
// LocalForward/RemoteForward: SSH accumulates these across blocks, so overlays
// would add to rather than replace the original values.
var hostFormReadOnlyForOverlay = map[int]bool{
	fieldAlias:         true,
	fieldLocalForward:  true,
	fieldRemoteForward: true,
}

var hostFormFields = []formField{
	{fieldAlias, "Alias", "", true},
	{fieldDisplayName, "Name", "", false},
	{fieldHostName, "Host / IP", "", true},
	{fieldUser, "User", "", false},
	{fieldPort, "Port", "", false},
	{fieldIdentityFile, "Key file", "Auth", false},
	{fieldPassword, "Password", "", false},
	{fieldPassphrase, "Passphrase", "", false},
	{fieldProxyJump, "ProxyJump", "Network", false},
	{fieldProxyCommand, "ProxyCommand", "", false},
	{fieldForwardAgent, "ForwardAgent", "", false},
	{fieldLocalForward, "LocalForward", "", false},
	{fieldRemoteForward, "RemoteFwd", "", false},
}

type hostForm struct {
	editMode         bool
	alias            string
	errorText        string
	focusOrder       []int
	inputs           []textinput.Model
	focusIndex       int // index into inputs (not into focusOrder)
	managed          bool
	passwordStored   bool
	clearPassword    bool
	passphraseStored bool
	clearPassphrase  bool
}

func newHostInputs(pwPlaceholder, ppPlaceholder string) []textinput.Model {
	inputs := make([]textinput.Model, fieldCount)

	inputs[fieldAlias] = newTextInput("web-hk-01", 48)
	inputs[fieldDisplayName] = newTextInput("Hong Kong Production", 48)
	inputs[fieldHostName] = newTextInput("203.0.113.10", 48)
	inputs[fieldUser] = newTextInput("root", 24)
	inputs[fieldPort] = newTextInput("22", 8)
	inputs[fieldProxyJump] = newTextInput("bastion.example.com", 48)
	inputs[fieldProxyCommand] = newTextInput("ssh -W %h:%p bastion", 48)
	inputs[fieldForwardAgent] = newTextInput("yes or no", 8)
	inputs[fieldLocalForward] = newTextInput("8080:localhost:80, 9090:...", 48)
	inputs[fieldRemoteForward] = newTextInput("9090:localhost:9090, ...", 48)
	inputs[fieldIdentityFile] = newTextInput("~/.ssh/id_ed25519", 48)

	if !secret.Available() {
		pwPlaceholder = "keyring unavailable"
		ppPlaceholder = "keyring unavailable"
	}
	inputs[fieldPassword] = newPasswordInput(pwPlaceholder, 48)
	inputs[fieldPassphrase] = newPasswordInput(ppPlaceholder, 48)

	return inputs
}

func newAddForm() hostForm {
	inputs := newHostInputs("optional, saved to system keychain", "key passphrase, saved to keychain")
	inputs[fieldPort].SetValue("22")
	return hostForm{focusOrder: hostFormFocusOrder, inputs: inputs}
}

func newEditForm(host model.Host) hostForm {
	inputs := newHostInputs("leave blank to keep current password", "leave blank to keep current passphrase")
	inputs[fieldAlias].SetValue(host.Alias)
	inputs[fieldDisplayName].SetValue(host.DisplayName)
	inputs[fieldHostName].SetValue(host.HostName)
	inputs[fieldUser].SetValue(host.User)
	inputs[fieldPort].SetValue(strconv.Itoa(cmp.Or(host.Port, 22)))
	inputs[fieldProxyJump].SetValue(host.ProxyJump)
	inputs[fieldProxyCommand].SetValue(host.ProxyCommand)
	inputs[fieldForwardAgent].SetValue(host.ForwardAgent)
	inputs[fieldLocalForward].SetValue(strings.Join(host.LocalForward, ", "))
	inputs[fieldRemoteForward].SetValue(strings.Join(host.RemoteForward, ", "))
	inputs[fieldIdentityFile].SetValue(host.IdentityFile)

	focusOrder := hostFormFocusOrder
	if !host.Managed {
		focusOrder = slices.DeleteFunc(slices.Clone(hostFormFocusOrder), func(idx int) bool {
			return hostFormReadOnlyForOverlay[idx]
		})
	}

	return hostForm{
		editMode:         true,
		alias:            host.Alias,
		managed:          host.Managed,
		focusOrder:       focusOrder,
		passwordStored:   host.PasswordStored,
		passphraseStored: host.PassphraseStored,
		inputs:           inputs,
	}
}

func newTextInput(placeholder string, width int) textinput.Model {
	input := textinput.New()
	input.Prompt = ""
	input.Placeholder = placeholder
	input.CharLimit = 256
	input.SetWidth(width)
	input.SetStyles(textInputStyles())
	return input
}

func newPasswordInput(placeholder string, width int) textinput.Model {
	input := newTextInput(placeholder, width)
	input.EchoMode = textinput.EchoPassword
	input.EchoCharacter = '*'
	return input
}

func (f *hostForm) init() tea.Cmd {
	return f.setFocus(f.focusOrder[0])
}

func (f *hostForm) setWidth(width int) {
	width = max(width, 16)
	for i := range f.inputs {
		f.inputs[i].SetWidth(width)
	}
	f.inputs[fieldPort].SetWidth(8)
	f.inputs[fieldForwardAgent].SetWidth(8)
}

func (f *hostForm) setFocus(index int) tea.Cmd {
	f.focusIndex = index
	var cmd tea.Cmd
	for i := range f.inputs {
		if i == index {
			cmd = f.inputs[i].Focus()
		} else {
			f.inputs[i].Blur()
		}
	}
	return cmd
}

func (f *hostForm) handleFocusKey(key string) (tea.Cmd, hostFormAction) {
	pos := slices.Index(f.focusOrder, f.focusIndex)
	switch key {
	case "up", "shift+tab":
		pos = (pos - 1 + len(f.focusOrder)) % len(f.focusOrder)
		return f.setFocus(f.focusOrder[pos]), hostFormNone
	case "down", "tab":
		pos = (pos + 1) % len(f.focusOrder)
		return f.setFocus(f.focusOrder[pos]), hostFormNone
	case "enter":
		if pos == len(f.focusOrder)-1 {
			return nil, hostFormSave
		}
		return f.setFocus(f.focusOrder[pos+1]), hostFormNone
	default:
		return nil, hostFormNone
	}
}

func toggleCredentialClear(stored bool, clearFlag *bool, input *textinput.Model) {
	if !stored && !*clearFlag {
		return
	}
	*clearFlag = !*clearFlag
	if *clearFlag {
		input.SetValue("")
	}
}

func (f *hostForm) update(msg tea.Msg) (tea.Cmd, hostFormAction) {
	if keyMsg, ok := msg.(tea.KeyPressMsg); ok {
		switch keyMsg.String() {
		case "esc":
			return nil, hostFormCancel
		case "ctrl+s":
			return nil, hostFormSave
		case "ctrl+x":
			if f.focusIndex == fieldPassphrase {
				toggleCredentialClear(f.passphraseStored, &f.clearPassphrase, &f.inputs[fieldPassphrase])
			} else {
				toggleCredentialClear(f.passwordStored, &f.clearPassword, &f.inputs[fieldPassword])
			}
			return nil, hostFormNone
		case "tab", "shift+tab", "up", "down", "enter":
			return f.handleFocusKey(keyMsg.String())
		}
	}

	var cmd tea.Cmd
	f.inputs[f.focusIndex], cmd = f.inputs[f.focusIndex].Update(msg)
	if strings.TrimSpace(f.inputs[fieldPassword].Value()) != "" {
		f.clearPassword = false
	}
	if strings.TrimSpace(f.inputs[fieldPassphrase].Value()) != "" {
		f.clearPassphrase = false
	}
	return cmd, hostFormNone
}

func (f *hostForm) createValues() (CreateHostInput, error) {
	alias := strings.TrimSpace(f.inputs[fieldAlias].Value())
	if alias == "" {
		return CreateHostInput{}, fmt.Errorf("alias is required")
	}

	hostName := strings.TrimSpace(f.inputs[fieldHostName].Value())
	if hostName == "" {
		return CreateHostInput{}, fmt.Errorf("host is required")
	}

	port := 22
	portValue := strings.TrimSpace(f.inputs[fieldPort].Value())
	if portValue != "" {
		parsed, err := strconv.Atoi(portValue)
		if err != nil || parsed < 1 || parsed > 65535 {
			return CreateHostInput{}, fmt.Errorf("port must be between 1 and 65535")
		}
		port = parsed
	}

	return CreateHostInput{
		Alias:         alias,
		DisplayName:   strings.TrimSpace(f.inputs[fieldDisplayName].Value()),
		HostName:      hostName,
		User:          strings.TrimSpace(f.inputs[fieldUser].Value()),
		Port:          port,
		ProxyJump:     strings.TrimSpace(f.inputs[fieldProxyJump].Value()),
		ProxyCommand:  strings.TrimSpace(f.inputs[fieldProxyCommand].Value()),
		ForwardAgent:  strings.TrimSpace(f.inputs[fieldForwardAgent].Value()),
		LocalForward:  strings.TrimSpace(f.inputs[fieldLocalForward].Value()),
		RemoteForward: strings.TrimSpace(f.inputs[fieldRemoteForward].Value()),
		IdentityFile:  strings.TrimSpace(f.inputs[fieldIdentityFile].Value()),
		Password:      f.inputs[fieldPassword].Value(),
		Passphrase:    f.inputs[fieldPassphrase].Value(),
	}, nil
}

func (f *hostForm) updateValues() (UpdateHostInput, error) {
	base, err := f.createValues()
	if err != nil {
		return UpdateHostInput{}, err
	}
	if !f.managed {
		// System hosts cannot be renamed; forward directives cannot be overridden.
		base.Alias = f.alias
		base.LocalForward = ""
		base.RemoteForward = ""
	}
	return UpdateHostInput{
		Alias:           f.alias,
		NewAlias:        base.Alias,
		DisplayName:     base.DisplayName,
		HostName:        base.HostName,
		User:            base.User,
		Port:            base.Port,
		ProxyJump:       base.ProxyJump,
		ProxyCommand:    base.ProxyCommand,
		ForwardAgent:    base.ForwardAgent,
		LocalForward:    base.LocalForward,
		RemoteForward:   base.RemoteForward,
		IdentityFile:    base.IdentityFile,
		Password:        base.Password,
		ClearPassword:   f.clearPassword,
		Passphrase:      base.Passphrase,
		ClearPassphrase: f.clearPassphrase,
	}, nil
}

func credentialStatusText(label, value string, stored, clearing bool) string {
	lower := strings.ToLower(label)
	if strings.TrimSpace(value) != "" {
		return fmt.Sprintf("%s: will replace stored %s on save", label, lower)
	}
	if clearing {
		return fmt.Sprintf("%s: will clear stored %s on save", label, lower)
	}
	if stored {
		return fmt.Sprintf("%s: already stored; leave blank to keep it", label)
	}
	return fmt.Sprintf("%s: not stored", label)
}

func (f hostForm) isEditable(fieldIndex int) bool {
	return slices.Contains(f.focusOrder, fieldIndex)
}

func (f hostForm) view(styles styleSet, width, height int) string {
	fieldWidth := formInputWidth(width)

	rows := []string{styles.sectionTitle.Render("New Server"), ""}
	if f.editMode {
		rows = []string{
			styles.sectionTitle.Render("Edit Server"),
			styles.sectionMeta.Render("Editing: " + f.alias),
			"",
		}
	}

	focusLine := 0
	currentLine := len(rows)

	for _, ff := range hostFormFields {
		if ff.section != "" {
			rows = append(rows, "", styles.formSection.Render(ff.section), "")
			currentLine += 3
		}

		labelText := ff.label
		if ff.required {
			labelText += " *"
		}

		if !f.isEditable(ff.index) {
			value := firstNonEmpty(strings.TrimSpace(f.inputs[ff.index].Value()), "-")
			row := lipgloss.JoinHorizontal(lipgloss.Top,
				styles.formLabel.Width(formLabelWidth).Render(labelText),
				styles.muted.Render(value+" (read-only)"),
			)
			rows = append(rows, row, "")
			currentLine += 2
			continue
		}

		focused := ff.index == f.focusIndex
		labelStyle, inputStyle := styles.formLabel, styles.inputBox
		if focused {
			labelStyle, inputStyle = styles.formLabelActive, styles.inputBoxActive
			focusLine = currentLine
		}

		row := lipgloss.JoinHorizontal(lipgloss.Top,
			labelStyle.Width(formLabelWidth).Render(labelText),
			inputStyle.Width(fieldWidth).Render(f.inputs[ff.index].View()),
		)
		// Every field reserves a second row to keep layout stable.
		// Focused field shows an accent underline; others get a blank line.
		underline := ""
		if focused {
			underline = strings.Repeat(" ", formLabelWidth) + styles.formUnderline.Render(strings.Repeat("─", fieldWidth))
		}
		rows = append(rows, row, underline)
		currentLine += 2
	}

	if f.editMode {
		rows = append(rows, "",
			styles.sectionMeta.Render(credentialStatusText("Password", f.inputs[fieldPassword].Value(), f.passwordStored, f.clearPassword)),
			styles.sectionMeta.Render(credentialStatusText("Passphrase", f.inputs[fieldPassphrase].Value(), f.passphraseStored, f.clearPassphrase)),
		)
	}

	body := lipgloss.JoinVertical(lipgloss.Left, rows...)

	availableHeight := height - styles.panelActive.GetVerticalFrameSize()
	errMsg := strings.TrimSpace(f.errorText)
	if errMsg == "" {
		body = scrollFormContent(body, focusLine, availableHeight)
		return styles.panelActive.Width(width).Height(height).Render(body)
	}

	errStyle := styles.errorText
	if innerWidth := width - styles.panelActive.GetHorizontalFrameSize(); innerWidth > 0 {
		errStyle = errStyle.Width(innerWidth)
	}
	errBlock := errStyle.Render(errMsg)
	errHeight := lipgloss.Height(errBlock)
	if maxErrLines := max(availableHeight-2, 1); errHeight > maxErrLines {
		errBlock = strings.Join(strings.Split(errBlock, "\n")[:maxErrLines], "\n")
		errHeight = maxErrLines
	}

	separatorHeight := 0
	if !f.editMode && availableHeight-errHeight-1 >= 2 {
		separatorHeight = 1
	}

	bodyHeight := max(availableHeight-errHeight-separatorHeight, 0)
	body = scrollFormContent(body, focusLine, bodyHeight)

	parts := make([]string, 0, 3)
	if body != "" {
		parts = append(parts, body)
		if separatorHeight > 0 {
			parts = append(parts, "")
		}
	}
	parts = append(parts, errBlock)

	return styles.panelActive.Width(width).Height(height).Render(lipgloss.JoinVertical(lipgloss.Left, parts...))
}
