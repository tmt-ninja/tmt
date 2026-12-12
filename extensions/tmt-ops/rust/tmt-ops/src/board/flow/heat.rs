//! The hourly matrix and the live diagram have independent paging.
use super::*;
use ratatui::{
    buffer::Buffer,
    crossterm::event::{MouseButton, MouseEvent, MouseEventKind},
};
use std::{collections::BTreeSet, sync::Arc};
type Route = (Arc<str>, Arc<str>);

#[derive(Default)]
pub(in crate::board) struct Heat {
    area: Cell<Rect>,
    hits: RefCell<Vec<(Rect, Route)>>,
    hovered: Option<Route>,
    pinned: RefCell<Option<Route>>,
    page: Cell<usize>,
    pages: Cell<usize>,
}

impl Heat {
    pub fn invalidate(&self) {
        self.area.set(Rect::default());
        self.hits.borrow_mut().clear();
    }
    fn hit(&self, event: MouseEvent) -> Option<Route> {
        self.hits
            .borrow()
            .iter()
            .find(|(r, _)| r.contains((event.column, event.row).into()))
            .map(|(_, key)| key.clone())
    }
    pub fn hover(&mut self, event: MouseEvent) -> bool {
        if self.pinned.get_mut().is_some() {
            return false;
        }
        let hit = self.hit(event);
        if self.hovered == hit {
            return false;
        }
        self.hovered = hit;
        true
    }
    pub fn click(&mut self, event: MouseEvent) -> bool {
        let area = self.area.get();
        if !area.contains((event.column, event.row).into()) {
            return false;
        }
        match event.kind {
            MouseEventKind::Down(MouseButton::Left) => {
                let hit = self.hit(event);
                self.hovered = hit.clone();
                let pin = self.pinned.get_mut();
                *pin = if *pin == hit { None } else { hit };
            }
            MouseEventKind::Down(MouseButton::Right) => {
                self.pinned.get_mut().take();
                self.hovered = None;
            }
            MouseEventKind::ScrollDown | MouseEventKind::ScrollUp => {
                let n = self.pages.get().max(1);
                self.page.set(
                    (self.page.get()
                        + if event.kind == MouseEventKind::ScrollDown {
                            1
                        } else {
                            n - 1
                        })
                        % n,
                );
                self.hovered = None;
            }
            _ => return false,
        }
        true
    }
    pub(super) fn paint(
        &self,
        buf: &mut Buffer,
        app: &App,
        r: Rect,
        data: &Traffic,
        edges: &[(usize, &str, &str, u64)],
        name: &impl Fn(&str) -> String,
    ) {
        self.area.set(r);
        let look = app.look();
        let dim = look.role(Role::Muted);
        let title = look.role(Role::Accent).add_modifier(Modifier::BOLD);
        let left = 16usize;
        let width = usize::from(r.width);
        let detail = (width / 3).clamp(30, 52);
        let available = width - left - detail - 2;
        let capacity = (available / 11).max(1);
        let height = usize::from(r.height - 1);
        // Keep high-volume routes first. Page both axes, so even a single
        // sender with many destinations has every route available.
        let mut rows = Vec::new();
        let mut seen = BTreeSet::new();
        let mut targets = BTreeMap::<usize, Vec<&str>>::new();
        let mut group = BTreeMap::new();
        for &(_, from, to, _) in edges {
            let band = *group.entry(from).or_insert_with(|| {
                rows.push(from);
                (rows.len() - 1) / height
            });
            if seen.insert((band, to)) {
                targets.entry(band).or_default().push(to);
            }
        }
        let pages: usize = targets.values().map(|t| t.len().div_ceil(capacity)).sum();
        self.pages.set(pages);
        let mut page = self.page.get().min(pages - 1);
        self.page.set(page);
        let (&band, cols) = targets
            .iter()
            .find(|(_, cols)| {
                let count = cols.len().div_ceil(capacity);
                if page < count {
                    true
                } else {
                    page -= count;
                    false
                }
            })
            .unwrap();
        let cols = &cols[page * capacity..cols.len().min((page + 1) * capacity)];
        let rows = &rows[band * height..rows.len().min((band + 1) * height)];
        let peak = edges[0].3;
        let total = edges.iter().map(|e| u128::from(e.3)).sum::<u128>();
        let route = |i: usize| {
            let f = &data.flows()[i];
            (f.sender.clone().unwrap(), f.recipient.clone().unwrap())
        };
        let mut pin = self.pinned.borrow_mut();
        if pin
            .as_ref()
            .is_some_and(|(a, b)| data.count(a, b).unwrap_or_default() == 0)
        {
            pin.take();
        }
        let default = edges
            .iter()
            .find(|e| rows.contains(&e.1) && cols.contains(&e.2))
            .unwrap();
        let active = pin
            .as_ref()
            .or(self.hovered.as_ref().filter(|(a, b)| {
                rows.contains(&a.as_ref())
                    && cols.contains(&b.as_ref())
                    && data.count(a, b).unwrap_or_default() > 0
            }))
            .cloned()
            .unwrap_or_else(|| route(default.0));
        buf.set_string(r.x, r.y, "HOT ROUTES 1h →", title);
        for (j, &from) in rows.iter().enumerate() {
            let y = r.y + 1 + j as u16;
            let role = crate::board::pulse::harness(app, from);
            buf.set_string(r.x, y, fit(&name(from), left - 1), look.role(role));
        }
        let mut hits = self.hits.borrow_mut();
        for (i, &to) in cols.iter().enumerate() {
            let x = r.x + (left + i * available / cols.len()) as u16;
            let len = (i + 1) * available / cols.len() - i * available / cols.len() - 1;
            buf.set_string(
                x,
                r.y,
                fit(&name(to), len),
                if to == active.1.as_ref() { title } else { dim },
            );
            for (j, &from) in rows.iter().enumerate() {
                let y = r.y + 1 + j as u16;
                let n = data.count(from, to).unwrap_or_default();
                if n == 0 {
                    buf.set_string(x, y, "·", look.role(Role::Dim));
                    continue;
                }
                let value = if n < 10000 {
                    n.to_string()
                } else {
                    compact(n.into())
                };
                let space = len - value.len().max(4).min(len - 2) - 1;
                let heat = ((n as f64 / peak as f64).sqrt() * space as f64).ceil() as usize;
                let selected = from == active.0.as_ref() && to == active.1.as_ref();
                let ink = if selected {
                    look.selection().add_modifier(Modifier::BOLD)
                } else {
                    look.role(crate::board::pulse::harness(app, from))
                };
                let symbol = match (n as f64 * 4. / peak as f64) as usize {
                    0 => "░",
                    1 => "▒",
                    2 => "▓",
                    _ => "█",
                };

                let label = format!(
                    "{}{} {:>4}",
                    symbol.repeat(heat),
                    " ".repeat(space - heat),
                    value
                );
                buf.set_stringn(x, y, label, len, ink);
                let key: Route = (Arc::from(from), Arc::from(to));
                if !app.flow.failed
                    && let Some((at, _)) = app.flow.recent.get(&key).and_then(|w| w.bins.back())
                    && at.elapsed() < Duration::from_secs(6)
                {
                    app.flow
                        .meters
                        .borrow_mut()
                        .push((Rect::new(x, y, heat as u16, 1), *at));
                }
                hits.push((Rect::new(x, y, len as u16, 1), key));
            }
        }
        let x = r.right() - detail as u16;
        for y in r.y..r.bottom() {
            buf.set_string(x - 2, y, "│", look.role(Role::Dim));
        }
        let (a, b) = &active;
        let n = data.count(a, b).unwrap_or_default();
        let recent = app.flow.recent.get(&active).filter(|_| !app.flow.failed);
        let line = |buf: &mut Buffer, row: u16, text: String, style| {
            buf.set_string(x, r.y + row, fit(&text, detail), style);
        };
        let pinned = if pin.is_some() { "◆ " } else { "" };
        line(buf, 0, format!("{pinned}{} → {}", name(a), name(b)), title);
        line(
            buf,
            1,
            format!(
                "{n} msgs · {:.1}% of volume",
                100. * n as f64 / total as f64
            ),
            look.role(Role::Text),
        );
        line(
            buf,
            2,
            recent.map_or_else(
                || {
                    if app.flow.failed {
                        "Stale · retrying".into()
                    } else {
                        "No observed gain · 2m".into()
                    }
                },
                |w| format!("+{} observed · 2m", w.total),
            ),
            dim,
        );
        line(
            buf,
            3,
            recent.map_or_else(|| "╌".repeat(24), |w| w.spark(Instant::now())),
            look.role(Role::Working),
        );
        if r.height >= 6 {
            line(buf, 4, "░ low   ▒   ▓   █ peak".into(), dim);
        }
        line(
            buf,
            r.height - 1,
            format!(
                "{} · wheel {}/{}",
                if pin.is_some() {
                    "Click to unpin"
                } else {
                    "Hover / click pin"
                },
                self.page.get() + 1,
                pages
            ),
            dim,
        );
    }
}
