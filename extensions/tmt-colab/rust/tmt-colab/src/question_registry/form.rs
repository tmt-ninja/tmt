//! The admitted form, encoded in the same field order as the browser.
use crate::page_check::Question;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};

/// What a person answered: the prompt, the kind and the choices in display order, and the round
/// it was asked in (#7452). The first round encodes as `[1,prompt,mode,choices]`, as every form did
/// before rounds, so its digest and the recorded forms stay the same; a later round as
/// `[2,round,prompt,mode,choices]`, so asking again with the same words is still a new form.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Form {
    round: u64,
    prompt: String,
    kind: String,
    choices: Vec<(String, Option<String>)>,
}

type Choices = Vec<(String, Option<String>)>;

impl Serialize for Form {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        if self.round <= 1 {
            (1u8, &self.prompt, &self.kind, &self.choices).serialize(serializer)
        } else {
            (2u8, self.round, &self.prompt, &self.kind, &self.choices).serialize(serializer)
        }
    }
}

impl<'de> Deserialize<'de> for Form {
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        #[derive(Deserialize)]
        #[serde(untagged)]
        enum Wire {
            Later(u8, u64, String, String, Choices),
            First(u8, String, String, Choices),
        }
        match Wire::deserialize(deserializer)? {
            Wire::First(1, prompt, kind, choices) => Ok(Self {
                round: 1,
                prompt,
                kind,
                choices,
            }),
            Wire::Later(2, round, prompt, kind, choices) if round >= 2 => Ok(Self {
                round,
                prompt,
                kind,
                choices,
            }),
            _ => Err(serde::de::Error::custom("unknown question form version")),
        }
    }
}

pub(crate) type AnswerForms = std::collections::BTreeMap<(String, String), Option<Form>>;

/// An absent current form preserves the registration's answer while its controls are removed.
/// An absent recorded form is the explicit grandfathered absence, never a wildcard.
pub fn applies(recorded: Option<&str>, current: Option<&str>) -> bool {
    current.is_none() || recorded == current
}

impl From<&Question> for Form {
    fn from(question: &Question) -> Self {
        Self {
            round: 1,
            prompt: question.title.clone(),
            kind: question.kind.clone(),
            choices: question
                .choices
                .iter()
                .map(|choice| (choice.label.clone(), choice.description.clone()))
                .collect(),
        }
    }
}

/// How an answer comment begins: `Answer to “<prompt>”: `, and from round 2 on
/// `Answer to “<prompt>” (round N): ` (#7452). The marker is display text: the answer's form, never
/// its words, says which round it answered.
pub fn answer_prefix(prompt: &str, round: u64) -> String {
    if round <= 1 {
        format!("Answer to “{prompt}”: ")
    } else {
        format!("Answer to “{prompt}” (round {round}): ")
    }
}

impl Form {
    pub fn prompt(&self) -> &str {
        &self.prompt
    }

    pub fn round(&self) -> u64 {
        self.round
    }

    pub fn selection<'a>(&self, body: &'a str) -> &'a str {
        let prefix = answer_prefix(self.prompt(), self.round);
        body.strip_prefix(&prefix)
            .map(|text| {
                text.rsplit_once("\nPage: ")
                    .map_or(text, |(answer, _)| answer)
            })
            .unwrap_or(body)
    }

    /// A question block's form for `round`, from its title and props (or an earlier round's entry,
    /// which holds the same keys): a short answer asks no choices.
    fn asked(round: u64, title: &str, props: &serde_json::Value) -> Self {
        let kind = props["kind"].as_str().unwrap_or("single");
        let choices = props["choices"]
            .as_array()
            .into_iter()
            .flatten()
            .filter(|_| kind != "short")
            .filter_map(|choice| choice.as_str().map(|label| (label.to_owned(), None)))
            .collect();
        Self {
            round,
            prompt: title.to_owned(),
            kind: kind.to_owned(),
            choices,
        }
    }

    /// The forms of a question block's earlier rounds, oldest first (#7452).
    pub fn earlier_rounds(block: &serde_json::Value) -> Vec<Self> {
        block["props"]["rounds"]
            .as_array()
            .into_iter()
            .flatten()
            .map(|round| {
                Self::asked(
                    round["round"].as_u64().unwrap_or(1),
                    round["title"].as_str().unwrap_or_default(),
                    round,
                )
            })
            .collect()
    }

    pub fn page_forms(
        source: &str,
        blocks: Option<&serde_json::Value>,
    ) -> std::collections::BTreeMap<String, Self> {
        if let Some(blocks) = blocks.and_then(serde_json::Value::as_object) {
            return blocks
                .iter()
                .filter(|(_, block)| {
                    block["type"] == "question"
                        && block.get("deleted").is_none()
                        && block["parent"]
                            .as_str()
                            .and_then(|id| blocks.get(id))
                            .is_none_or(|parent| parent.get("deleted").is_none())
                })
                .map(|(id, block)| {
                    let props = &block["props"];
                    let round = props["round"].as_u64().unwrap_or(1);
                    let title = block["text"]["s"].as_str().unwrap_or_default();
                    (id.clone(), Self::asked(round, title, props))
                })
                .collect();
        }
        crate::page_check::check(source)
            .into_iter()
            .flat_map(|report| report.questions)
            .map(|question| (question.id.clone(), Self::from(&question)))
            .collect()
    }

    pub fn digest(&self) -> String {
        let encoded = serde_json::to_vec(self).expect("form contains only strings and a version");
        Sha256::digest(encoded)
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn removal_and_restoration_preserve_only_the_recorded_form() {
        let cases: Vec<serde_json::Value> = serde_json::from_str(include_str!(
            "../../../../contracts/vectors/question-form-lifecycle-v1.json"
        ))
        .unwrap();
        for case in cases {
            let recorded = if case["legacy"] == true {
                &case["atUpgrade"]
            } else {
                &case["atSend"]
            };
            let states: Vec<_> = case["current"]
                .as_array()
                .unwrap()
                .iter()
                .map(|current| applies(recorded.as_str(), current.as_str()))
                .collect();
            assert_eq!(
                serde_json::json!(states),
                case["answered"],
                "{}",
                case["name"]
            );
        }
    }
    #[test]
    fn form_digests_match_shared_vectors() {
        let cases: Vec<serde_json::Value> = serde_json::from_str(include_str!(
            "../../../../contracts/vectors/question-form-v1.json"
        ))
        .unwrap();
        for case in cases {
            let form: Form = serde_json::from_value(case["form"].clone()).unwrap();
            assert_eq!(form.digest(), case["sha256"]);
        }
    }
}
