use super::{OptionalExtension, OwnerTransaction, params};
use crate::{Result, page::diagram_draws::Draw};
use std::collections::BTreeMap;

impl OwnerTransaction<'_> {
    pub(crate) fn diagram_writer(
        &self,
        page: &str,
        epoch: &str,
        block: &str,
        digest: &str,
    ) -> Result<Option<String>> {
        Ok(self.tx.query_row(
            "SELECT agent FROM diagram_writers WHERE page=? AND epoch=? AND block=? AND digest=?",
            params![page, epoch, block, digest], |row| row.get(0),
        ).optional()?)
    }

    pub(crate) fn diagram_notice(
        &self,
        page: &str,
        block: &str,
        digest: &str,
    ) -> Result<Option<(String, String)>> {
        Ok(self
            .tx
            .query_row(
                "SELECT device,nonce FROM diagram_notices WHERE page=? AND block=? AND digest=?",
                params![page, block, digest],
                |row| Ok((row.get(0)?, row.get(1)?)),
            )
            .optional()?)
    }

    pub(crate) fn claim_diagram_notice(
        &mut self,
        page: &str,
        block: &str,
        digest: &str,
        device: &str,
        nonce: &str,
    ) -> Result<bool> {
        if let Some(previous) = self.diagram_notice(page, block, digest)? {
            return Ok(previous.0 == device && previous.1 == nonce);
        }
        // Never evict a prior claim to make room: a retained claim is the at-most-once fence.
        let inserted = self.tx.execute(
            "INSERT INTO diagram_notices(page,block,digest,device,nonce)
             SELECT ?1,?2,?3,?4,?5 WHERE
             (SELECT COUNT(*) FROM diagram_notices WHERE page=?1) < ?6",
            params![
                page,
                block,
                digest,
                device,
                nonce,
                crate::limits::DIAGRAM_NOTICES_PER_PAGE
            ],
        )?;
        Ok(inserted == 1)
    }

    pub(crate) fn put_diagram_writers(
        &mut self,
        page: &str,
        epoch: &str,
        agent: Option<&str>,
        sources: &BTreeMap<String, String>,
    ) -> Result<()> {
        for (block, digest) in sources {
            if let Some(agent) = agent {
                self.tx.execute(
                    "INSERT INTO diagram_writers(page,block,epoch,digest,agent) VALUES(?,?,?,?,?)
                     ON CONFLICT(page,block) DO UPDATE SET epoch=excluded.epoch,
                     digest=excluded.digest,agent=excluded.agent",
                    params![page, block, epoch, digest, agent],
                )?;
            } else {
                self.tx.execute(
                    "DELETE FROM diagram_writers WHERE page=? AND block=?",
                    params![page, block],
                )?;
            }
        }
        Ok(())
    }

    pub(crate) fn diagram_draws(
        &self,
        page: &str,
        epoch: &str,
    ) -> Result<BTreeMap<String, (Vec<u8>, Draw)>> {
        let mut query = self
            .tx
            .prepare("SELECT block,digest,outcome FROM diagram_draws WHERE page=? AND epoch=?")?;
        let mut rows = query.query([page, epoch])?;
        let mut draws = BTreeMap::new();
        while let Some(row) = rows.next()? {
            let outcome = serde_json::from_slice::<Draw>(&row.get::<_, Vec<u8>>(2)?)?;
            draws.insert(row.get(0)?, (row.get(1)?, outcome));
        }
        Ok(draws)
    }

    pub(crate) fn retain_diagram_draws(
        &mut self,
        page: &str,
        epoch: &str,
        current: &BTreeMap<&str, [u8; 32]>,
    ) -> Result<()> {
        let mut query = self
            .tx
            .prepare("SELECT block,epoch,digest FROM diagram_draws WHERE page=?")?;
        let mut rows = query.query([page])?;
        let mut stale = Vec::new();
        while let Some(row) = rows.next()? {
            let block: String = row.get(0)?;
            let saved_epoch: String = row.get(1)?;
            let digest: Vec<u8> = row.get(2)?;
            if saved_epoch != epoch
                || current
                    .get(block.as_str())
                    .is_none_or(|at| *at != digest.as_slice())
            {
                stale.push(block);
            }
        }
        drop(rows);
        drop(query);
        for block in stale {
            self.tx.execute(
                "DELETE FROM diagram_draws WHERE page=? AND block=?",
                params![page, block],
            )?;
        }
        Ok(())
    }

    pub(crate) fn put_diagram_draw(
        &mut self,
        page: &str,
        epoch: &str,
        block: &str,
        digest: &[u8; 32],
        outcome: &Draw,
    ) -> Result<()> {
        let bytes = serde_json::to_vec(outcome)?;
        self.tx.execute(
            "INSERT INTO diagram_draws(page,block,epoch,digest,outcome) VALUES(?,?,?,?,?)
             ON CONFLICT(page,block) DO UPDATE SET epoch=excluded.epoch,digest=excluded.digest,
             outcome=excluded.outcome WHERE diagram_draws.epoch!=excluded.epoch
             OR diagram_draws.digest!=excluded.digest OR diagram_draws.outcome!=excluded.outcome",
            params![page, block, epoch, digest.as_slice(), bytes],
        )?;
        Ok(())
    }
}
