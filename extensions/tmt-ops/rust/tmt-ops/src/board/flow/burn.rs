//! Local, frame-scoped controls for the one-minute leaderboard.
use crate::board::app::App;
use ratatui::{
    buffer::Buffer,
    crossterm::event::{MouseButton, MouseEvent, MouseEventKind},
    layout::Rect,
    style::Modifier,
};
use std::cell::Cell;
use tmt_cli_style::Role;

#[derive(Default)]
pub(in crate::board) struct Burn {
    pub agents: bool,
    pub area: Cell<Rect>,
    page: Cell<usize>,
    pages: Cell<usize>,
}

impl Burn {
    pub fn toggle(&mut self) {
        self.agents = !self.agents;
        self.page.set(0);
    }
    pub fn mouse(&mut self, event: MouseEvent) -> bool {
        let r = self.area.get();
        if !r.contains((event.column, event.row).into()) {
            return false;
        }
        let dx = event.column - r.x;
        match event.kind {
            MouseEventKind::Down(MouseButton::Left) if event.row == r.y && dx < 19 => {
                if self.agents != (dx >= 11) {
                    self.toggle();
                }
            }
            MouseEventKind::Down(MouseButton::Left)
                if event.row == r.bottom() - 1 && dx >= r.width - 12 =>
            {
                self.turn(dx >= r.width - 6);
            }
            MouseEventKind::ScrollDown => self.turn(true),
            MouseEventKind::ScrollUp => self.turn(false),
            _ => return false,
        }
        true
    }
    fn turn(&self, next: bool) {
        let n = self.pages.get().max(1);
        self.page
            .set((self.page.get() + if next { 1 } else { n - 1 }) % n);
    }
    pub fn start(&self, area: Rect, items: usize, capacity: usize) -> usize {
        self.area.set(area);
        let pages = items.div_ceil(capacity).max(1);
        self.pages.set(pages);
        self.page.set(self.page.get().min(pages - 1));
        self.page.get() * capacity
    }
    pub fn paint(&self, buf: &mut Buffer, app: &App, area: Rect, reporting: &str) {
        let look = app.look();
        for (offset, text, chosen) in [
            (0, " Providers ", !self.agents),
            (11, " Agents ", self.agents),
        ] {
            let ink = if chosen {
                look.selection().add_modifier(Modifier::BOLD)
            } else {
                look.role(Role::Muted)
            };
            buf.set_string(area.x + offset, area.y, text, ink);
        }
        let y = area.bottom() - 1;
        let pages = self.pages.get();
        let start = area
            .x
            .max(area.x.saturating_sub(51) + 56)
            .min(area.right() - 31);
        let width = usize::from((area.right() - 12).saturating_sub(start));
        let label = if width >= 45 && !self.agents {
            format!("BURN / 60s   {reporting} reporting  ·  5h/7d left")
        } else if width >= 46 && pages > 1 {
            format!("BURN / 60s   {reporting} reporting  ·  4 switch")
        } else if width >= 30 {
            format!("BURN / 60s   {reporting} reporting")
        } else {
            format!("BURN / 60s  {reporting}")
        };
        buf.set_stringn(start, y, label, width, look.role(Role::Muted));
        if pages > 1 {
            let page = self.page.get() + 1;
            buf.set_stringn(
                area.right() - 12,
                y,
                format!(" ‹ {page:^3}/{pages:^3} › "),
                12,
                look.role(Role::Link),
            );
        } else {
            buf.set_string(area.right() - 10, y, "  4 switch", look.role(Role::Muted));
        }
    }
}
