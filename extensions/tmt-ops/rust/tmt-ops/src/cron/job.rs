//! A squad room's cron jobs as plain values: the shape Ops projects Core's jobs into.
use super::{Error, Schedule};
use serde_json::{Value, json};
use std::collections::BTreeMap;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Pause {
    pub by: String,
    pub at_ms: i64,
}

/// References are core UUIDs admitted by the CLI. This owner never resolves
/// names, tests presence or substitutes message content.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Job {
    id: u64,
    pub room_id: String,
    pub owner_id: Option<String>,
    pub message: String,
    pub schedule: Schedule,
    pub revision: u64,
    pub pause: Option<Pause>,
}

fn corrupt(message: impl Into<String>) -> Error {
    Error::new("SQUAD_CRON_STORE_INVALID", message)
}
fn string(value: &Value, key: &str) -> Result<String, Error> {
    value[key]
        .as_str()
        .map(str::to_owned)
        .ok_or_else(|| corrupt(format!("Missing job {key}.")))
}

impl Job {
    pub fn new(room_id: String, owner_id: String, message: String, schedule: Schedule) -> Self {
        Self {
            id: 0,
            room_id,
            owner_id: Some(owner_id),
            message,
            schedule,
            revision: 1,
            pause: None,
        }
    }
    pub fn id(&self) -> String {
        format!("c{}", self.id)
    }
    pub fn state(&self) -> &'static str {
        if self.owner_id.is_none() {
            "no owner"
        } else if self.pause.is_some() {
            "paused"
        } else {
            "on"
        }
    }
    pub fn document(&self) -> Value {
        json!({"id":self.id(),"roomId":self.room_id,"ownerId":self.owner_id,"message":self.message,"schedule":self.schedule.document(),"revision":self.revision,"state":self.state(),"pause":self.pause.as_ref().map(|p| json!({"by":p.by,"atMs":p.at_ms}))})
    }
    /// Decode a legacy-shaped projection without opening or mutating a store.
    pub fn from_document(value: &Value) -> Result<Self, Error> {
        let id = string(value, "id")?
            .strip_prefix('c')
            .and_then(|n| n.parse().ok())
            .filter(|n| *n > 0)
            .ok_or_else(|| corrupt("Invalid job id."))?;
        let pause = if value["pause"].is_null() {
            None
        } else {
            Some(Pause {
                by: string(&value["pause"], "by")?,
                at_ms: value["pause"]["atMs"]
                    .as_i64()
                    .ok_or_else(|| corrupt("Invalid pause time."))?,
            })
        };
        let job = Self {
            id,
            room_id: string(value, "roomId")?,
            owner_id: if value["ownerId"].is_null() {
                None
            } else {
                Some(string(value, "ownerId")?)
            },
            message: string(value, "message")?,
            schedule: Schedule::from_document(&value["schedule"])
                .map_err(|e| corrupt(e.to_string()))?,
            revision: value["revision"]
                .as_u64()
                .filter(|n| *n > 0)
                .ok_or_else(|| corrupt("Invalid job revision."))?,
            pause,
        };
        if value["state"] != job.state() {
            return Err(corrupt("Job state disagrees with its owner/pause."));
        }
        job.validate()?;
        Ok(job)
    }
    fn validate(&self) -> Result<(), Error> {
        if self.room_id.is_empty()
            || self.owner_id.as_ref().is_some_and(|id| id.is_empty())
            || self.revision == 0
            || (self.owner_id.is_none() && self.pause.is_none())
            || self.pause.as_ref().is_some_and(|p| p.by.is_empty())
        {
            return Err(corrupt("Invalid job ownership/revision."));
        }
        if self.message.len() > 1048576 {
            return Err(corrupt("Job messages are at most 1 MiB of UTF-8."));
        }
        Ok(())
    }
}

/// Counters survive removal of the last job; a human c-id is never reused.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Jobs {
    counters: BTreeMap<String, u64>,
    jobs: Vec<Job>,
}

impl Jobs {
    pub fn jobs(&self) -> &[Job] {
        &self.jobs
    }
    pub fn find_mut(&mut self, squad: &str, id: &str) -> Option<&mut Job> {
        self.jobs
            .iter_mut()
            .find(|j| j.room_id == squad && j.id() == id)
    }
    pub fn remove(&mut self, squad: &str, id: &str) -> Option<Job> {
        let index = self
            .jobs
            .iter()
            .position(|j| j.room_id == squad && j.id() == id)?;
        Some(self.jobs.remove(index))
    }
    pub fn insert(&mut self, mut job: Job) -> Result<String, Error> {
        job.validate()?;
        let counter = self.counters.entry(job.room_id.clone()).or_default();
        let id = counter
            .checked_add(1)
            .ok_or_else(|| corrupt("Job id space exhausted."))?;
        job.id = id;
        *counter = id;
        self.jobs.push(job);
        Ok(format!("c{id}"))
    }
    /// Pause departure jobs in the same store transaction. A pre-existing pause
    /// retains its author/time; only explicit service Resume can clear it.
    pub fn pause_owner(
        &mut self,
        room_id: &str,
        identity_id: &str,
        now_ms: i64,
    ) -> Result<Vec<String>, Error> {
        let mut paused = Vec::new();
        for job in &mut self.jobs {
            if job.room_id != room_id || job.owner_id.as_deref() != Some(identity_id) {
                continue;
            }
            if job.pause.is_none() {
                job.revision = job
                    .revision
                    .checked_add(1)
                    .ok_or_else(|| corrupt("Job revision space exhausted."))?;
                job.pause = Some(Pause {
                    by: identity_id.into(),
                    at_ms: now_ms,
                });
            }
            paused.push(job.id());
        }
        Ok(paused)
    }

    pub fn document(&self) -> Value {
        json!({"version":2,"counters":self.counters,"jobs":self.jobs.iter().map(Job::document).collect::<Vec<_>>()})
    }
    /// Decode a version 2 document.
    pub fn from_document(value: &Value) -> Result<Self, Error> {
        if value["version"] != 2 {
            if value["version"].as_u64().is_some_and(|version| version > 2) {
                return Err(Error::new(
                    "SQUAD_CRON_STORE_NEWER",
                    "Cron timers were written by a newer Ops. Upgrade Ops, then retry.",
                ));
            }
            return Err(corrupt("Unsupported cron store version."));
        }
        let jobs = Self::parse_document(value)?;
        jobs.validate()?;
        Ok(jobs)
    }

    fn parse_document(value: &Value) -> Result<Self, Error> {
        let counters = value["counters"]
            .as_object()
            .ok_or_else(|| corrupt("Missing job counters."))?
            .iter()
            .map(|(key, value)| {
                value
                    .as_u64()
                    .map(|n| (key.clone(), n))
                    .ok_or_else(|| corrupt("Invalid job counter."))
            })
            .collect::<Result<_, _>>()?;
        let jobs = value["jobs"]
            .as_array()
            .ok_or_else(|| corrupt("Missing jobs."))?
            .iter()
            .map(Job::from_document)
            .collect::<Result<_, _>>()?;
        Ok(Self { counters, jobs })
    }
    fn validate(&self) -> Result<(), Error> {
        if self
            .counters
            .keys()
            .any(|room| !crate::operation::uuid_like(room))
        {
            return Err(corrupt("Cron counter keys must be room UUIDs."));
        }
        let mut keys = std::collections::BTreeSet::new();
        for job in &self.jobs {
            job.validate()?;
            if job.id == 0
                || self.counters.get(&job.room_id).is_none_or(|n| *n < job.id)
                || !keys.insert((&job.room_id, job.id))
            {
                return Err(corrupt("Duplicate job or invalid counter."));
            }
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests;
