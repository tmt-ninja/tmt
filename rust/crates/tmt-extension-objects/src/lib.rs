//! Generic wire primitives for the extension object channel: canonical identifiers,
//! fixed-width binary encodings, the protocol bounds, bounded strict JSON admission
//! and the typed request, result, admission callback and origin lifecycle frames.
//! On Unix it also carries them: the channel handshake, bounded frame I/O and an owned
//! bus driver. It names no Remote or Colab type and grants no authority: an identifier or digest proves
//! nothing about who may use it.
#[cfg(unix)]
mod carrier;
mod codec;
mod error;
mod frame;
mod ids;
pub mod limits;
pub mod sync;

#[cfg(unix)]
pub use carrier::{
    Budget, Budgets, Bus, Caps, ChannelFrame, Expect, Fault, Idle, Link, Offer, Reason, Refusal,
    Role, Stage, StampedChannelFrame, StampedObjectFrame, accept, accept_head, negotiate,
    negotiate_http, negotiate_sync, unsupported_hint,
};
pub use codec::{decode_length, decode_length_for_version};
pub use error::ErrorClass;
pub use frame::{
    Admission, Admit, AdmitInput, BeginInput, Call, Checkpoint, Config, ConfigInput, Context,
    Decision, Disclosure, ErrorCode, Frame, LIST_ENTRIES, Limit, Limits, ListInput, Listed,
    Listing, Method, NamespaceInput, Operation, Origin, OriginPhase, OriginState, Outcome,
    PartAdmit, PartInput, Projection, ReadInput, RemoveInput, Request, ResultFrame, Retained,
    State, StatusInput, Success, TransferAdmit, TransferBounds, TransferInput, Usage, UsageScope,
    decode, encode,
};
pub use ids::{Bytes32, Chunk, Counter, Policy, Sha256Hex, Uuid4};
