use super::{OwnerTransaction, params};
use crate::{Result, page::diagram_draws::Draw};
use std::collections::BTreeMap;

impl OwnerTransaction<'_> {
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
