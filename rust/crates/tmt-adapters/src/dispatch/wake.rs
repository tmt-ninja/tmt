//! The one-shot advisory wake after canonical dispatch acceptance has committed.
use super::*;
use crate::storage::Storage;
use tmt_core::settings::Settings;
pub struct DispatchWake<'a> {
    pub sender: &'a str,
    pub text: &'a str,
    pub passthrough: bool,
}
/// At most this many recipients of one roster post are woken; the rest stay inbox work.
const ROSTER_WAKE_MAX: usize = 8;
pub fn wake_direct(
    storage: &mut Storage,
    receipt: &DispatchReceipt,
    created: bool,
    settings: &Settings,
    input: DispatchWake<'_>,
) -> Option<WakeState> {
    if !created || receipt.items.len() != 1 || receipt.items[0].acceptance != Acceptance::Queued {
        return None;
    }
    Some(wake_item(storage, &receipt.items[0], settings, &input))
}
/// A roster post to the lead or to mentioned members is the person asking each of them
/// directly, so each newly queued recipient gets the same one-shot wake as a direct
/// request (#5704). The states are advisory and not reported; `requests.show` observes them.
pub fn wake_roster(
    storage: &mut Storage,
    receipt: &DispatchReceipt,
    created: bool,
    settings: &Settings,
    input: DispatchWake<'_>,
) {
    if !created {
        return;
    }
    for item in receipt
        .items
        .iter()
        .filter(|item| item.acceptance == Acceptance::Queued)
        .take(ROSTER_WAKE_MAX)
    {
        wake_item(storage, item, settings, &input);
    }
}
fn wake_item(
    storage: &mut Storage,
    item: &DispatchItem,
    settings: &Settings,
    input: &DispatchWake<'_>,
) -> WakeState {
    let delay =
        std::time::Duration::from_secs_f64(settings.paste_enter_delay_ms.min(500.0) / 1000.0);
    // Unknown whether the recipient captures replies (#7126): typing a reply command to one that
    // does would break its replies, so nothing is typed and the wake is retried later.
    let captures = match storage.reply_capturing_driver(&item.recipient_id) {
        Ok(driver) => driver.is_some(),
        Err(_) if !input.passthrough => return WakeState::Claimed,
        Err(_) => false,
    };
    if input.passthrough {
        crate::delivery::deliver_request(
            storage,
            &item.request_id,
            &item.recipient_id,
            input.text,
            delay,
        )
    } else if captures {
        // A driver that captures replies gets the whole request typed alone, with no reply
        // command; its capture starts before the text is typed (#7126).
        match crate::delivery::deliver_released(
            storage,
            &item.request_id,
            &item.recipient_id,
            delay,
        ) {
            Ok(crate::delivery::Released::Typed(delivery)) => delivery.wake_state(),
            Ok(crate::delivery::Released::NotClaimed(state)) => state,
            Ok(crate::delivery::Released::Closed) => WakeState::Unavailable,
            Err(_) => WakeState::Claimed,
        }
    } else {
        // A short request arrives whole with its reply command; a longer one, or one
        // that can no longer be answered, gets the pointer to the retained request.
        let message = crate::digest::short_request_text(
            storage,
            &item.request_id,
            crate::delivery::INLINE_REQUEST_BYTES,
        )
        .ok()
        .flatten()
        .map(|frame| crate::delivery::inline_wake(input.sender, &item.request_id, &frame))
        .unwrap_or_else(|| {
            crate::delivery::queued_wake(
                input.sender,
                Some(input.text),
                &item.request_id,
                &item.recipient_id,
            )
        });
        crate::delivery::wake_request(
            storage,
            &item.request_id,
            &item.recipient_id,
            &message,
            delay,
        )
    }
}
