//! Shared overlay dispatch; each current controller owns its surface.

use crate::board::app::{App, Overlay};
use ratatui::{Frame, layout::Rect};

pub(super) fn render(frame: &mut Frame, app: &App, body: Rect, look: crate::look::Look) {
    app.peek_areas.clear();
    let set = |overlay, outer| app.peek_areas.set(overlay, outer);
    app.render_provider_answer(frame, body);
    app.render_terminal_rename(frame, body);
    if app.overlay() == Some(Overlay::TerminalKeys)
        && let Some(form) = &app.terminal_keys
    {
        set(Overlay::TerminalKeys, Some(form.paint(frame, app, body)));
    }
    if app.overlay() == Some(Overlay::Standalone) {
        app.standalone.render(frame, app, body);
        set(Overlay::Standalone, Some(app.standalone.outer()));
    }
    // The `?` panel is the lowest layer: dialogs opened from its settings rows paint above it.
    if app.help {
        crate::board::help::render(frame, app, body);
    }
    if let Some(switch) = &app.switch_tool
        && app.switch_tool_shown()
    {
        switch.render(frame, app, look, body);
    }
    if let Some(editor) = &app.idle_alert_editor
        && app.idle_alert_shown()
    {
        editor.render(frame, app, body);
    }
    if let Some(member) = &app.new_member
        && app.new_member_shown()
    {
        member.render(frame, app, look, body);
    }
    if let Some(session) = &app.member_session {
        session.render(frame, app, look, body);
        set(Overlay::MemberSession, session.modal_outer());
    }
    if let Some(dialog) = &app.offline_resume.dialog
        && dialog.shown
    {
        dialog.render(frame, app, body);
    }
    if let Some(notes) = &app.notes_overlay
        && app.right_tab != crate::board::shell::RightTab::Checklist
    {
        notes.render(frame, app, look, body);
        set(Overlay::Notes, notes.modal_outer());
    }
    if let Some(recovery) = &app.recovery
        && recovery.active
    {
        recovery.render(frame, look, body);
        set(Overlay::Recovery, recovery.modal_outer());
    }
    if let Some(discovery) = &app.discovery
        && discovery.active
    {
        discovery.render(frame, look, body);
        set(Overlay::Discovery, discovery.modal_outer());
    }
    if let Some(checklist) = &app.checklist
        && checklist.active
    {
        checklist.render(frame, look, body);
        set(Overlay::Checklist, checklist.modal_outer());
    }
    if app.usage_controls {
        crate::board::overview::chart::host::render_controls(frame, app, body);
    }
    if let Some(details) = &app.quota_details {
        details.borrow_mut().render(frame, app, body);
    }
    if let Some(basis) = &app.estimate_basis {
        basis.borrow_mut().render(frame, app, body);
    }
    if app.overlay() == Some(Overlay::ActivityPlan)
        && let Some(form) = &app.orchestration.form
    {
        set(Overlay::ActivityPlan, Some(form.paint(frame, app, body)));
    }
    if app.overlay() == Some(Overlay::ActivityJob)
        && let Some(job) = &app.orchestration.job_text
    {
        set(Overlay::ActivityJob, Some(job.paint(frame, app, body)));
    }
    if let Some(why) = &app.orchestration.why {
        why.borrow_mut().render(frame, app, body);
    }
    if let Some(unread) = &app.unread_overlay {
        unread.render(frame, app, body);
    }
    if app.overlay() == Some(Overlay::Held) {
        crate::board::digest::held::render(frame, app, body);
    }
    if let Some(menu) = &app.menu {
        let anchor = menu.anchor;
        let body = if let Some(anchor) = anchor {
            let screen = if menu.title == "Terminal keys" {
                frame.area()
            } else {
                body
            };
            let Some(area) = crate::board::member_links::menu_area(
                screen,
                anchor,
                menu.entries.len() as u16 + 4,
            ) else {
                return;
            };
            area
        } else {
            body
        };
        let mut surface = menu.surface.borrow_mut();
        let surface = surface.get_or_insert_with(|| {
            crate::board::menu_surface::MenuSurface::with_anchor(
                &menu.title,
                &menu.entries,
                anchor.is_some(),
            )
        });
        surface.render(&menu.entries, menu.selected, frame, look, body);
        if let Some(anchor) = anchor
            && menu.title == "Terminal keys"
            && frame.area().width >= 100
            && body.y == anchor.bottom()
        {
            let x = (anchor.x + anchor.width / 2).clamp(body.x + 1, body.right() - 2);
            tmt_tui::components::strip::paint_left(
                frame.buffer_mut(),
                Rect::new(x, body.y, 1, 1),
                ratatui::text::Line::styled("┴", look.role(tmt_cli_style::Role::Dim)),
            );
        }
        // An anchored dropdown fills its area; a docked menu reports where its sheet was drawn.
        let outer = if anchor.is_some() {
            Some(body)
        } else {
            surface.outer()
        };
        if let Some(outer) = outer {
            app.peek_areas.set_menu(outer);
        }
    }
    if let Some(list) = &app.cron_list {
        let scope_name = list.scope.as_deref().and_then(|room| {
            app.workspace_snapshot()?
                .roster
                .squads
                .iter()
                .find(|squad| squad.room_id == room)
                .map(|squad| squad.name.as_str())
        });
        list.render(
            &app.cron,
            scope_name,
            &app.row_details.expanded,
            app.cron.now_ms(),
            app.clock_place(),
            frame,
            look,
            body,
        );
        if let Some(outer) = list.modal_outer() {
            app.peek_areas
                .set(crate::board::app::Overlay::CronList, Some(outer));
        }
    }
    if let Some(picker) = &app.theme_picker {
        crate::board::theme_picker::render(frame, picker, look, body);
        set(Overlay::Theme, picker.surface.borrow().outer());
    }
    if let Some(picker) = &app.panels_picker {
        crate::board::panels_picker::render(frame, picker, look, body);
        set(
            Overlay::Panels,
            crate::board::panels_picker::modal_outer(picker),
        );
    }
    if let Some(overlay) = &app.settings {
        crate::board::settings::render(frame, overlay, look, body);
        set(
            Overlay::Settings,
            crate::board::settings::modal_outer(overlay),
        );
    }
    crate::board::row_detail::render_reader(frame, app, body);
    if let Some(details) = &app.monitor_details {
        details.render(frame, app, body);
    }
    app.render_paste_preview(frame, body);
    if let Some(review) = &app.cron_review {
        review.render(frame, app, body);
    }
    if let Some(confirm) = &app.confirm {
        confirm.render(frame, app, body);
    }
}
