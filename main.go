package main

// - [/] connect to a database (if not connected on startup)
// - [ ] open like a popup/form where user can enter DSN. Maybe a bunch questions?
// - [/] list tables -> this is ugly, we can do better
// - [x] pick a table

// - [ ] "status" bar where you can filter (by equal = , not equal <>, greater than >, less than <, >=, <=, ~~ like, ~~* ilike, in, is), sort
// - [/] displayed table (columns + types, rows, selectable)
// - [ ] export selected rows (csv, json, sql)
// - [ ] shows keys and foreign keys

// - [ ] delete?
// - [ ] insert row
// - [ ] insert column

// - [/] update row ("inline"/ popup form)
// UPDATE IS NOT WORKING YET

// - [ ] text area query
// - [ ] save query
// - [ ] list saved queries
// - [ ] execute query
// - [ ] save result of query (as table, csv, json, sq
// - [ ] status bar with server status
// - [ ] status bar with current table, limit, offset
// - [ ] help

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/charmbracelet/lipgloss"

	"github.com/evertras/bubble-table/table"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jackc/pgx/v5"
	overlay "github.com/rmhubbert/bubbletea-overlay"
)

var (
	purple    = lipgloss.Color("99")
	lightGray = lipgloss.Color("241")

	tableBoxFocused = lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(purple).Padding(0, 1)
	tableBoxBlurred = lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(lightGray).Padding(0, 1)
	headerStyle     = lipgloss.NewStyle().Bold(true).Foreground(purple).BorderForeground(lightGray).Padding(0, 1)
	cellStyle       = lipgloss.NewStyle().BorderForeground(lightGray).Padding(0, 1)
	selectedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("229")).Background(lipgloss.Color("57"))
	helpStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	taBoxFocused    = lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(purple).Padding(0, 1)
	taBoxBlurred    = lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(lightGray).Padding(0, 1)
)

var (
	customBorder = table.Border{
		Top:    "",
		Left:   " ",
		Right:  " ",
		Bottom: "",

		TopRight:    "",
		TopLeft:     "",
		BottomRight: "",
		BottomLeft:  "",

		TopJunction:    "",
		LeftJunction:   "",
		RightJunction:  "",
		BottomJunction: "",
		InnerJunction:  "│",

		InnerDivider: "│",
	}
)


type state int

const (
	stateAskDSN state = iota
	stateConnecting
	stateMain
	statePickTable
)

type connectMsg struct {
	pool *pgxpool.Pool
	err  error
}

type tableRef struct{ Schema, Name string }

type tablesFetchedMsg struct {
	items []tableRef
	err   error
}

type appModel struct {
	state                       state
	in                          textinput.Model
	dsn                         string
	pool                        *pgxpool.Pool
	err                         error
	w, h                        int
	ta                          textarea.Model
	tbl                         table.Model
	focusTop                    bool
	mainBuilt                   bool
	limit, offset               int
	pickTbl                     table.Model
	tables                      []tableRef
	currentSchema, currentTable string
	primaryKeys                 []string
	// full result cache for horizontal column scroll
	fullCols     []table.Column
	fullRows     []table.Row
	fullWidths   []int
	colStart     int
	showOverlay  bool
	overlayData  table.Row
	popupOverlay popup
}

type queryResultMsg struct {
	cols []table.Column
	rows []table.Row
	err  error
}

type popupSavedMsg struct{ Key, Value string }

type updateDoneMsg struct {
	rows int
	err  error
}

type popup struct {
	w, h         int
	lst          list.Model
	editing      bool
	editKey      string
	showFullHelp bool
	ta           textarea.Model
	inputs       []textinput.Model
	focus        int
	err          string
}

type kvItem struct{ title, desc string }

func (i kvItem) Title() string       { return i.title }
func (i kvItem) Description() string { return i.desc }
func (i kvItem) FilterValue() string { return i.title }

type helpKM struct {
	short []key.Binding
	full  [][]key.Binding
}

func (h helpKM) ShortHelp() []key.Binding  { return h.short }
func (h helpKM) FullHelp() [][]key.Binding { return h.full }

func (p *popup) Init() tea.Cmd {
	return nil
}

func (p *popup) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		p.w, p.h = m.Width, m.Height
		// resize list
		lw := p.w - 8
		if lw < 20 {
			lw = 20
		}
		if lw > 80 {
			lw = 80
		}
		lh := p.h - 8
		if lh < 6 {
			lh = 6
		}
		if lh > 20 {
			lh = 20
		}
		p.lst.SetSize(lw-4, lh-4)
		// resize textarea if editing
		if p.editing {
			innerW := (p.w - 4) - 6
			if innerW < 1 {
				innerW = 1
			}
			innerH := (p.h - 4) - 4
			if innerH < 1 {
				innerH = 1
			}
			p.ta.SetWidth(innerW)
			p.ta.SetHeight(innerH)
		}
	case tea.KeyMsg:
		if p.editing {
			switch m.String() {
			case "esc":
				p.editing = false
				return p, nil
			case "enter":
				idx := p.lst.GlobalIndex()
				newItem := kvItem{title: p.editKey, desc: p.ta.Value()}
				setCmd := p.lst.SetItem(idx, newItem)
				p.editing = false
				// also emit a popupSavedMsg so parent can update DB
				saveCmd := func() tea.Msg { return popupSavedMsg{Key: p.editKey, Value: newItem.desc} }
				return p, tea.Batch(setCmd, saveCmd)
			}
			p.ta, cmd = p.ta.Update(m)
			return p, cmd
		}
		// not editing: handle Enter to switch to textarea, '?' to toggle full help
		switch m.String() {
		case "enter":
			if sel := p.lst.SelectedItem(); sel != nil {
				if kv, ok := sel.(kvItem); ok {
					p.editing = true
					p.editKey = kv.title
					p.ta = textarea.New()
					p.ta.SetValue(kv.desc)
					p.ta.Focus()
					innerW := (p.w - 4) - 6
					if innerW < 1 {
						innerW = 1
					}
					innerH := (p.h - 4) - 4
					if innerH < 3 {
						innerH = 3
					}
					p.ta.SetWidth(innerW)
					p.ta.SetHeight(innerH)
					return p, textarea.Blink
				}
			}
		case "?":
			p.showFullHelp = !p.showFullHelp
			return p, nil
		}
	}
	p.lst, cmd = p.lst.Update(msg)
	return p, cmd
}

func (p *popup) View() string {
	// Outer box size
	w := p.w - 4
	if w < 20 {
		w = 20
	}
	if w > 60 {
		w = 60
	}
	h := p.h - 4
	if h < 6 {
		h = 6
	}

	// Compute inner content size
	innerW := w - 6 // 2 border + 4 padding
	if innerW < 1 {
		innerW = 1
	}
	innerH := h - 4 // 2 border + 2 padding
	if innerH < 1 {
		innerH = 1
	}

	var content string
	if p.editing {
		// Build textarea help with the same helper styles
		bindings := []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		}
		helpView := p.lst.Help.ShortHelpView(bindings)
		hv := lipgloss.Height(helpView)
		p.ta.SetWidth(innerW)
		p.ta.SetHeight(innerH - hv - 1)
		content = p.ta.View() + "\n\n" + helpView
	} else {
		// Build help first and size the list to avoid overflow
		short := p.lst.ShortHelp()
		filtered := make([]key.Binding, 0, len(short))
		for _, b := range short {
			if b.Help().Key != "/" {
				filtered = append(filtered, b)
			}
		}
		km := helpKM{short: filtered, full: p.lst.FullHelp()}
		p.lst.Help.ShowAll = p.showFullHelp
		helpView := p.lst.Help.View(km)
		hv := lipgloss.Height(helpView)
		listH := innerH - hv - 1
		if listH < 3 {
			listH = 3
		}
		p.lst.SetSize(innerW, listH)
		content = p.lst.View() + "\n\n" + helpView
	}

	box := lipgloss.NewStyle().
		Border(lipgloss.NormalBorder()).
		BorderForeground(purple).
		Padding(1, 2).
		Width(w).
		Height(h).
		Render(content)
	return box
}

func (p *popup) SetupFromRow(r table.Row, w, h int) {
	p.w, p.h = w, h
	keys := make([]string, 0, len(r.Data))
	for k := range r.Data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]list.Item, 0, len(keys))
	for _, k := range keys {
		items = append(items, kvItem{title: k, desc: fmt.Sprint(r.Data[k])})
	}
	p.lst = list.New(items, list.NewDefaultDelegate(), 0, 0)
	p.lst.Title = fmt.Sprintf("Row (%d columns)", len(keys))
	p.lst.SetShowStatusBar(true)
	p.lst.SetShowFilter(false)
	p.lst.SetShowHelp(false) // hide built-in short help; we'll render our own
	p.lst.DisableQuitKeybindings()
	p.lst.AdditionalShortHelpKeys = func() []key.Binding {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "edit")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close")),
		}
	}
	p.lst.AdditionalFullHelpKeys = func() []key.Binding {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "edit")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close")),
		}
	}
	// initial size so it renders immediately
	wBox := p.w - 10
	if wBox < 20 {
		wBox = 20
	}
	if wBox > 60 {
		wBox = 60
	}
	hBox := p.h - 10
	if hBox < 6 {
		hBox = 6
	}
	if hBox > 16 {
		hBox = 16
	}
	p.lst.SetSize(wBox-4, hBox-4)

}

type staticView struct {
	s string
}

func (v staticView) Init() tea.Cmd {
	return nil
}

func (v staticView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return v, nil
}

func (v staticView) View() string {
	return v.s
}

func newAppModel(dsn string) appModel {
	m := appModel{}
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		ti := textinput.New()
		ti.Placeholder = "postgres://user:pass@host:5432/db?sslmode=disable"
		ti.Prompt = "DSN > "
		ti.CharLimit = 4096
		ti.Focus()
		m.state = stateAskDSN
		m.in = ti
		return m
	}
	m.state = stateConnecting
	m.dsn = dsn
	return m
}

func (m *appModel) buildPickTable() {
	km := table.DefaultKeyMap()
	km.RowDown.SetKeys("down", "j")
	km.RowUp.SetKeys("up", "k")

	cols := []table.Column{
		table.NewColumn("schema", "schema", 20),
		table.NewColumn("table", "table", 32),
	}

	m.pickTbl = table.New(cols).
		Border(customBorder).
		WithRows(nil).
		Focused(true).
		WithPageSize(max(m.h-4, 10)).
		WithKeyMap(km)

	m.pickTbl = styleTable(m.pickTbl, true)
}

func (m appModel) Init() tea.Cmd {
	if m.state == stateConnecting {
		return connectCmd(m.dsn)
	}
	if m.state == stateAskDSN {
		return textinput.Blink
	}
	return nil
}

func (m *appModel) fillPickRows(items []tableRef) {
	rows := make([]table.Row, len(items))
	for i, it := range items {
		rows[i] = table.NewRow(table.RowData{
			"schema": it.Schema,
			"table":  it.Name,
		})
	}
	m.pickTbl = m.pickTbl.WithRows(rows)
}

func fetchTablesCmd(pool *pgxpool.Pool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		const q = `
			SELECT table_schema, table_name
			FROM information_schema.tables
			WHERE table_type='BASE TABLE'
				AND table_schema NOT IN ('pg_catalog', 'information_schema')
			ORDER BY 1,2`
		rows, err := pool.Query(ctx, q)
		if err != nil {
			return tablesFetchedMsg{err: err}
		}
		defer rows.Close()
		var out []tableRef
		for rows.Next() {
			var s, n string
			if err := rows.Scan(&s, &n); err != nil {
				return tablesFetchedMsg{err: err}
			}
			out = append(out, tableRef{Schema: s, Name: n})
		}
		if rows.Err() != nil {
			return tablesFetchedMsg{err: rows.Err()}
		}
		return tablesFetchedMsg{items: out}
	}
}

type pkColsMsg struct {
	cols []string
	err  error
}

func fetchPKCmd(pool *pgxpool.Pool, schema, name string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		const q = `
			SELECT kcu.column_name
			FROM information_schema.table_constraints tc
			JOIN information_schema.key_column_usage kcu
			  ON kcu.table_schema = tc.table_schema
			 AND kcu.table_name = tc.table_name
			 AND kcu.constraint_name = tc.constraint_name
			WHERE tc.table_schema = $1
			  AND tc.table_name = $2
			  AND tc.constraint_type = 'PRIMARY KEY'
			ORDER BY kcu.ordinal_position`
		rows, err := pool.Query(ctx, q, schema, name)
		if err != nil {
			return pkColsMsg{err: err}
		}
		defer rows.Close()
		var cols []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return pkColsMsg{err: err}
			}
			cols = append(cols, c)
		}
		if rows.Err() != nil {
			return pkColsMsg{err: rows.Err()}
		}
		return pkColsMsg{cols: cols}
	}
}

func (m *appModel) buildMain() {
	m.limit, m.offset = 100, 0
	m.ta = textarea.New()
	m.ta.Placeholder = "SELECT * FROM schema.table LIMIT 10;"
	m.ta.SetHeight(8)
	if m.w > 0 {
		w := m.w - 4
		if w < 10 {
			w = 80
		}
		m.ta.SetWidth(w)
	} else {
		m.ta.SetWidth(76)
	}
	m.ta.Focus()

	// Compute initial table height dynamically
	topH := m.ta.Height()
	fixed := 5 // 1 newline + 2 textarea border + 2 table border
	info := 1  // help line
	if m.currentTable != "" {
		info++
	}
	if m.err != nil {
		info++
	}
	initH := 12
	if m.h > 0 {
		initH = m.h - topH - (fixed + info)
		if initH < 3 {
			initH = 3
		}
	}
	m.tbl = table.New([]table.Column{
		table.NewFlexColumn("result", "result", 1),
	}).
		WithRows(nil).
		WithPageSize(12).
		WithTargetWidth(max(m.w-2, 60)).
		Border(customBorder)

	m.tbl = styleTable(m.tbl, false)
	m.tbl = m.tbl.Focused(false)
	m.focusTop, m.mainBuilt = true, true
	m.applyLayout()
}

func (m appModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.showOverlay {
		switch msg := msg.(type) {
		case tea.KeyMsg:
			if msg.String() == "esc" && !m.popupOverlay.editing {
				m.showOverlay = false
				return m, nil
			}
			pm, cmd := m.popupOverlay.Update(msg)
			if pp, ok := pm.(*popup); ok {
				m.popupOverlay = *pp
			}
			return m, cmd
		case tea.WindowSizeMsg:
			pm, _ := m.popupOverlay.Update(msg)
			if pp, ok := pm.(*popup); ok {
				m.popupOverlay = *pp
			}
			// fall through
		case popupSavedMsg:
			// run DB update using current overlayData and PKs
			return m, updateRowCmd(m.pool, m.currentSchema, m.currentTable, msg.Key, msg.Value, m.primaryKeys, m.overlayData)
		default:
			pm, cmd := m.popupOverlay.Update(msg)
			if pp, ok := pm.(*popup); ok {
				m.popupOverlay = *pp
			}
			return m, cmd
		}
	}

	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch m.state {
		case statePickTable:
			switch msg.String() {
			case "enter":
				idx := m.pickTbl.GetHighlightedRowIndex()
				if idx < 0 || idx >= len(m.tables) {
					return m, nil
				}
				sel := m.tables[idx] // tableRef{Schema, Name}
				m.currentSchema, m.currentTable = sel.Schema, sel.Name

				if !m.mainBuilt {
					m.buildMain()
				}
				m.applyLayout()
				m.offset = 0
				m.ta.SetValue(fmt.Sprintf(
					"SELECT * FROM %s.%s LIMIT %d;",
					quoteIdent(sel.Schema), quoteIdent(sel.Name), m.limit,
				))
				m.state = stateMain
				return m, tea.Batch(
					runQueryCmd(m.pool, m.ta.Value(), m.limit, m.offset),
					fetchPKCmd(m.pool, sel.Schema, sel.Name),
				)
			case "esc":
				if !m.mainBuilt {
					m.buildMain()
					m.applyLayout()
				}
				m.state = stateMain
				return m, nil
			case "q", "ctrl+c":
				return m, tea.Quit
			}
			var cmd tea.Cmd
			m.pickTbl, cmd = m.pickTbl.Update(msg)
			return m, cmd
		case stateAskDSN:
			switch msg.String() {
			case "enter":
				v := m.in.Value()
				if v != "" {
					m.dsn = v
					m.err = nil
					m.state = stateConnecting
					return m, connectCmd(m.dsn)
				}
			case "ctrl+c", "esc":
				return m, tea.Quit
			}
		case stateMain:
			switch msg.String() {
			case "ctrl+r", "enter":
				if m.focusTop {
					m.offset = 0
					return m, runQueryCmd(m.pool, m.ta.Value(), m.limit, m.offset)
				}

				if !m.focusTop {
					row := m.tbl.GetVisibleRows()[m.tbl.GetHighlightedRowIndex()]
					m.overlayData = row
					// Ensure PKs are loaded before editing
					var cmd tea.Cmd
					if len(m.primaryKeys) == 0 && m.currentSchema != "" && m.currentTable != "" {
						cmd = fetchPKCmd(m.pool, m.currentSchema, m.currentTable)
					}
					m.popupOverlay.SetupFromRow(row, m.w, m.h)
					m.showOverlay = true
					return m, cmd
				}
				return m, nil
			case "left":
				return m, nil
			case "right":
				return m, nil
			case "h", "l":
				return m, nil
			case "tab":
				m.focusTop = !m.focusTop
				if m.focusTop {
					m.ta.Focus()
					m.tbl = m.tbl.Focused(false)
					m.tbl = styleTable(m.tbl, false)
				} else {
					m.ta.Blur()
					m.tbl = m.tbl.Focused(true)
					m.tbl = styleTable(m.tbl, true)
				}
				return m, nil
			case "ctrl+t":
				m.state = statePickTable
				if len(m.tables) == 0 {
					return m, fetchTablesCmd(m.pool)
				}
				return m, nil
			case "ctrl+c":
				return m, tea.Quit
			}
		}
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.state == stateMain && m.mainBuilt {
			m.applyLayout()
		}
		if m.state == statePickTable {
			m.pickTbl = m.pickTbl.WithPageSize(max(m.h-4, 10))
		}
		return m, nil
	case connectMsg:
		if msg.err != nil {
			m.err = msg.err
			m.state = stateAskDSN

			ti := textinput.New()
			ti.Placeholder = "postgres://user:pass@host:5432/db?sslmode=disable"
			ti.Prompt = "DSN > "
			ti.CharLimit = 4096
			ti.SetValue(maskDSN(m.dsn))
			ti.Focus()
			m.in = ti
			return m, textinput.Blink
		}
		m.pool, m.err = msg.pool, nil
		m.state = statePickTable
		m.buildPickTable()
		return m, fetchTablesCmd(m.pool)
	case tablesFetchedMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.tables = msg.items
		m.fillPickRows(m.tables)
		m.pickTbl = m.pickTbl.WithHighlightedRow(0)
		return m, nil
	case pkColsMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.primaryKeys = msg.cols
		return m, nil
	case updateDoneMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		if msg.rows == 0 {
			m.err = fmt.Errorf("no rows updated — check primary keys and row values")
			return m, nil
		}
		m.showOverlay = false
		return m, runQueryCmd(m.pool, m.ta.Value(), m.limit, m.offset)
	case queryResultMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}

		// Calculate widths from headers and data
		widths := make([]int, len(msg.cols))
		keys := make([]string, len(msg.cols))
		for i, c := range msg.cols {
			keys[i] = c.Key()
			w := runewidth.StringWidth(c.Title())
			if w < 10 {
				w = 10
			}
			if w > 80 {
				w = 80
			}
			widths[i] = w
		}

		for _, r := range msg.rows {
			for i, key := range keys {
				val := ""
				if cell, ok := r.Data[key]; ok {
					switch v := cell.(type) {
					case string:
						val = v
					default:
						val = fmt.Sprint(v)
					}
				}
				if w := runewidth.StringWidth(val); w > widths[i] {
					if w > 80 {
						widths[i] = 80
					} else {
						widths[i] = w
					}
				}
			}
		}

		// Fit to textarea width
		m.applyLayout()
		target := m.ta.Width()
		if target <= 0 {
			target = max(m.w, 10)
		}
		// include padding in widths and clamp to target
		sep := max(len(widths)-1, 0)
		for i := range widths {
			widths[i] = widths[i] + 2*1
		}
		used := 0
		for _, w := range widths {
			used += w
		}
		used += sep
		const minCol = 5
		for used > target {
			idx := -1
			maxw := -1
			for i, w := range widths {
				if w > maxw && w > minCol {
					maxw = w
					idx = i
				}
			}
			if idx == -1 {
				break
			}
			widths[idx]--
			used--
		}

		cols := make([]table.Column, len(msg.cols))
		for i, c := range msg.cols {
			_ = i
			cols[i] = table.NewFlexColumn(c.Key(), c.Title(), 1)
		}

		rows := make([]table.Row, len(msg.rows))
		for ri, r := range msg.rows {
			data := table.RowData{}
			for _, key := range keys {
				val := ""
				if cell, ok := r.Data[key]; ok {
					switch v := cell.(type) {
					case string:
						val = v
					default:
						val = fmt.Sprint(v)
					}
				}
				data[key] = val
			}
			rows[ri] = table.NewRow(data)
		}

		m.err = nil
		h := m.tbl.PageSize()
		if h <= 0 {
			h = max(m.h-15, 10)
		}
		focused := m.tbl.GetFocused()

		// this is where the table is really built apparently
		m.tbl = table.New(cols).
			WithRows(rows).
			WithPageSize(h).
			WithTargetWidth(max(m.w-4, 60)).
			Border(customBorder)

		m.tbl = styleTable(m.tbl, focused)
		m.tbl = m.tbl.Focused(focused)
		return m, nil
	}

	var cmd tea.Cmd
	if m.state == stateAskDSN {
		m.in, cmd = m.in.Update(msg)
	} else if m.state == stateMain {
		if m.focusTop {
			m.ta, cmd = m.ta.Update(msg)
		} else {
			m.tbl, cmd = m.tbl.Update(msg)
		}
	}
	return m, cmd
}

func (m *appModel) applyLayout() {
	if m.w == 0 || m.h == 0 {
		return
	}
	// Width for textarea
	// Fit textarea inside its box (2 borders + 2 padding)
	innerTA := m.w - 4
	if innerTA < 10 {
		innerTA = max(1, m.w-2)
	}
	m.ta.SetWidth(innerTA)
	// Height of the top editor including its border box
	topBox := taBoxBlurred.Render(m.ta.View())
	topH := lipgloss.Height(topBox)
	// Footer height: help + optional table line + optional error line
	// help := helpStyle.Render("Tab: focus  Ctrl+Enter/Ctrl+R: run  Ctrl+T: tables  Ctrl+C: quit")
	footH := 5 // lipgloss.Height(help)
	// Compute table body height: total - top - newline - table borders - header row - footer
	headerLines := 2
	body := m.h - topH - 1 - 2 - headerLines - footH
	if body < 1 {
		body = 1
	}
	m.tbl = m.tbl.WithPageSize(body).WithTargetWidth(m.w - 4)
	m.pickTbl = m.pickTbl.WithPageSize(max(m.h-4, 10))
}

func styleTable(t table.Model, focused bool) table.Model {
	t = t.
		WithBaseStyle(cellStyle).
		HeaderStyle(headerStyle).
		Border(customBorder)
	if focused {
		t = t.HighlightStyle(selectedStyle).Focused(true)
	} else {
		t = t.Focused(false)
	}
	return t
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (m appModel) baseView() string {
	switch m.state {
	case stateAskDSN:
		s := "Enter Postgres connection string:\n\n" + m.in.View() + "\n\nEnter: connect Ctrl+C: quit"
		if m.err != nil {
			s += "\n\nError: " + friendlyErr(m.err)
		}
		return s + "\n"
	case stateConnecting:
		return "Connecting to Postgres... \n"
	case stateMain:
		top := taBoxBlurred.Render(m.ta.View())
		if m.focusTop {
			top = taBoxFocused.Render(m.ta.View())
		}
		tblBox := tableBoxBlurred
		if !m.focusTop {
			tblBox = tableBoxFocused
		}
		content := top + "\n" + tblBox.Render(m.tbl.View())
		// content += "\n" + helpStyle.Render("Tab: focus  Ctrl+Enter/Ctrl+R: run  h/l or ←/→: scroll cols  Ctrl+T: tables  Ctrl+C: quit")
		// if m.currentTable != "" {
		// 	content += fmt.Sprintf("\nTable: %s.%s  LIMIT: %d  OFFSET: %d", m.currentSchema, m.currentTable, m.limit, m.offset)
		// }
		// if m.err != nil {
		// 	content += "\nError: " + friendlyErr(m.err)
		// }

		debug := fmt.Sprintf("term: %d x %d | ta: %d x %d | table focused: %t | showOverlay: %t | overlayData: %t | highlighted: %d",
			m.w, m.h, m.ta.Width(), m.ta.Height(),
			m.tbl.GetFocused(), m.showOverlay, len(m.overlayData.Data) > 0,
			m.tbl.GetHighlightedRowIndex(),
		)
		content += "\n\n" + helpStyle.Render(debug)

		return content
	case statePickTable:
		content := "Select a table:\n\n" + tableBoxFocused.Render(m.pickTbl.View()) + "\n\n" + helpStyle.Render("Enter: select table  ESC/q: back to main")
		return content
	default:
		return ""
	}
}

func (m appModel) View() string {
	if m.showOverlay {
		bg := staticView{s: m.baseView()}
		ov := overlay.New(&m.popupOverlay, bg, overlay.Center, overlay.Center, 0, 0)
		return ov.View()

	} else {
		return m.baseView()
	}
}

func connectCmd(dsn string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			return connectMsg{err: fmt.Errorf("invalid connection string: %w", err)}
		}
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol

		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err == nil {
			err = pool.Ping(ctx)
		}

		if err != nil {
			if pool != nil {
				pool.Close()
			}
			return connectMsg{err: err}
		}

		return connectMsg{pool: pool}
	}
}

func friendlyErr(err error) string {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout: server unreachable or SSL handshake stalled"
	case errors.As(err, &pgErr):
		return fmt.Sprintf("%s (SQLSTATE %s)", pgErr.Message, pgErr.Code)
	default:
		return err.Error()
	}
}

func maskDSN(dsn string) string {
	if u, err := url.Parse(dsn); err == nil && u.User != nil {
		user := u.User.Username()
		if _, has := u.User.Password(); has {
			u.User = url.UserPassword(user, "****")
		}
		return u.String()
	}
	return maskKeywordDSN(dsn)
}

func maskKeywordDSN(s string) string {
	parts := strings.Fields(s)
	for i, p := range parts {
		if strings.HasPrefix(strings.ToLower(p), "password=") {
			parts[i] = "password=****"
		}
	}
	return strings.Join(parts, " ")
}

func runQueryCmd(pool *pgxpool.Pool, sqlText string, limit, offset int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		q := strings.TrimSpace(sqlText)
		if strings.HasSuffix(q, ";") {
			q = strings.TrimSuffix(q, ";")
		}
		wrapped := fmt.Sprintf("with q as (%s) select * from q limit %d offset %d", q, limit, offset)

		rows, err := pool.Query(ctx, wrapped)
		if err != nil {
			return queryResultMsg{err: err}
		}
		defer rows.Close()

		fd := rows.FieldDescriptions()
		cols := make([]table.Column, len(fd))
		keys := make([]string, len(fd))
		for i, f := range fd {
			name := string(f.Name)
			if name == "" {
				name = fmt.Sprintf("col_%d", i+1)
			}
			keys[i] = name
			cols[i] = table.NewColumn(name, name, 16)
		}

		var out []table.Row
		for rows.Next() {
			raw := rows.RawValues()
			data := table.RowData{}
			for i, b := range raw {
				if b == nil {
					data[keys[i]] = "NULL"
				} else {
					data[keys[i]] = string(b)
				}
			}
			out = append(out, table.NewRow(data))
		}
		if rows.Err() != nil {
			return queryResultMsg{err: rows.Err()}
		}
		return queryResultMsg{cols: cols, rows: out}
	}
}

func sqlLit(s string) string {
	// treat literal NULL specially
	if strings.EqualFold(strings.TrimSpace(s), "NULL") {
		return "NULL"
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func updateRowCmd(pool *pgxpool.Pool, schema, name, col, val string, pks []string, row table.Row) tea.Cmd {
	return func() tea.Msg {
		if pool == nil {
			return updateDoneMsg{err: fmt.Errorf("db not connected")}
		}
		if schema == "" || name == "" {
			return updateDoneMsg{err: fmt.Errorf("no table selected")}
		}
		if len(pks) == 0 {
			return updateDoneMsg{err: fmt.Errorf("no primary key found for %s.%s", schema, name)}
		}
		set := fmt.Sprintf("%s = %s", quoteIdent(col), sqlLit(val))
		var whs []string
		for _, pk := range pks {
			v := fmt.Sprint(row.Data[pk])
			whs = append(whs, fmt.Sprintf("%s = %s", quoteIdent(pk), sqlLit(v)))
		}
		q := fmt.Sprintf("UPDATE %s.%s SET %s WHERE %s RETURNING 1", quoteIdent(schema), quoteIdent(name), set, strings.Join(whs, " AND "))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var one int
		err := pool.QueryRow(ctx, q).Scan(&one)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return updateDoneMsg{rows: 0, err: nil}
			}
			return updateDoneMsg{rows: 0, err: err}
		}
		return updateDoneMsg{rows: 1, err: nil}
	}
}

func main() {
	var dsn string
	if len(os.Args) > 1 {
		dsn = os.Args[1]
	}

	m := newAppModel(dsn)
	final, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	if err != nil {
		fmt.Println("fatal:", err)
		os.Exit(1)
	}
	if am, ok := final.(appModel); ok && am.pool != nil {
		am.pool.Close()
	}
}
