//! `kargo-yaml chart-versions <chart>` reads a Helm chart repository index
//! (YAML or JSON) from stdin and writes the versions of one chart to stdout as
//! JSON:
//!
//!     kargo-yaml chart-versions <chart> < index.yaml
//!     {"versions":["1.1.0","1.0.0"]}
//!
//! The index comes from a server that a Kargo Project's users choose, and the
//! controller that calls this serves every Project, so reading it must not
//! cost memory in proportion to what the server sends. serde-saphyr streams
//! parser events straight into the visitors below without building a tree of
//! the document, and everything outside `entries.<chart>[*].version` is
//! skipped with `IgnoredAny`, so memory is bounded by the versions kept.

use std::fmt;
use std::io::{self, BufReader, Write};

use serde::de::{self, DeserializeSeed, Deserializer, IgnoredAny, MapAccess, SeqAccess, Visitor};

/// The largest index read, in bytes. It matches the limit Helm applies, and
/// the limit the controller applies to what it sends.
const MAX_INDEX_BYTES: usize = 100 << 20;

/// The most entries kept for the chart. It matches the limit Helm applies to
/// a whole index.
const MAX_CHART_ENTRIES: usize = 100_000;

#[derive(serde::Serialize)]
struct Output {
    versions: Vec<String>,
}

/// Writes the versions of `chart` in the index on stdin to stdout.
pub fn run(chart: &str) -> Result<(), String> {
    let versions =
        chart_versions(BufReader::new(io::stdin().lock()), chart).map_err(|e| e.to_string())?;
    let mut stdout = io::stdout().lock();
    serde_json::to_writer(&mut stdout, &Output { versions }).map_err(|e| e.to_string())?;
    stdout.flush().map_err(|e| e.to_string())
}

fn options() -> serde_saphyr::Options {
    let mut budget = serde_saphyr::Budget::default();
    budget.max_reader_input_bytes = Some(MAX_INDEX_BYTES);
    // Events, nodes and scalars are counted as they stream past, not kept, so
    // these bound time rather than memory. Allow as many as an index of
    // MAX_INDEX_BYTES can hold: real indices exceed the defaults (bitnami's
    // has 1.26M nodes).
    budget.max_events = MAX_INDEX_BYTES;
    budget.max_nodes = MAX_INDEX_BYTES;
    budget.max_total_scalar_bytes = MAX_INDEX_BYTES;
    // Anchored nodes are copied and kept so that aliases can replay them.
    // Index generators do not write anchors, so keep little.
    budget.max_recorded_anchor_events = 10_000;
    budget.max_recorded_anchor_bytes = 1 << 20;
    let mut options = serde_saphyr::Options::default();
    options.budget = Some(budget);
    // Rejecting duplicate keys, or expanding merge keys (<<), means
    // remembering every key of every open mapping, including the ones
    // skipped: a mapping of a million distinct keys takes ~300 MB. Neither is
    // done. The visitors below reject duplicates of the keys they read
    // instead, as yaml.v3, which the controller used before, did, and <<
    // reads as an ordinary key, which they skip. Index generators write
    // neither duplicates nor merge keys.
    options.duplicate_keys = serde_saphyr::DuplicateKeyPolicy::PassThrough;
    options.merge_keys = serde_saphyr::MergeKeyPolicy::AsOrdinary;
    options
}

fn chart_versions<R: io::Read>(index: R, chart: &str) -> Result<Vec<String>, serde_saphyr::Error> {
    serde_saphyr::with_deserializer_from_reader_with_options(index, options(), |de| {
        IndexSeed { chart }.deserialize(de)
    })
}

/// The index document: a mapping in which only `entries` is read.
struct IndexSeed<'a> {
    chart: &'a str,
}

impl<'de> DeserializeSeed<'de> for IndexSeed<'_> {
    type Value = Vec<String>;

    fn deserialize<D: Deserializer<'de>>(self, de: D) -> Result<Self::Value, D::Error> {
        de.deserialize_any(self)
    }
}

impl<'de> Visitor<'de> for IndexSeed<'_> {
    type Value = Vec<String>;

    fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("a repository index")
    }

    fn visit_unit<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(Vec::new())
    }

    fn visit_none<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(Vec::new())
    }

    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self::Value, A::Error> {
        let mut versions = None;
        while let Some(key) = map.next_key::<String>()? {
            if key == "entries" {
                if versions.is_some() {
                    return Err(de::Error::duplicate_field("entries"));
                }
                versions = Some(map.next_value_seed(EntriesSeed { chart: self.chart })?);
            } else {
                map.next_value::<IgnoredAny>()?;
            }
        }
        Ok(versions.unwrap_or_default())
    }
}

/// The value of `entries`: a mapping of chart names to their entries, in
/// which only the chart's entries are read.
struct EntriesSeed<'a> {
    chart: &'a str,
}

impl<'de> DeserializeSeed<'de> for EntriesSeed<'_> {
    type Value = Vec<String>;

    fn deserialize<D: Deserializer<'de>>(self, de: D) -> Result<Self::Value, D::Error> {
        de.deserialize_any(self)
    }
}

impl<'de> Visitor<'de> for EntriesSeed<'_> {
    type Value = Vec<String>;

    fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("a mapping of chart names to entries")
    }

    fn visit_unit<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(Vec::new())
    }

    fn visit_none<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(Vec::new())
    }

    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self::Value, A::Error> {
        let mut versions = None;
        while let Some(key) = map.next_key::<String>()? {
            if key == self.chart {
                if versions.is_some() {
                    return Err(de::Error::custom(format!(
                        "chart {:?} is listed more than once",
                        self.chart
                    )));
                }
                versions = Some(map.next_value_seed(ChartSeed)?);
            } else {
                map.next_value::<IgnoredAny>()?;
            }
        }
        Ok(versions.unwrap_or_default())
    }
}

/// The chart's entries: a sequence of mappings, of which only `version` is
/// read.
struct ChartSeed;

impl<'de> DeserializeSeed<'de> for ChartSeed {
    type Value = Vec<String>;

    fn deserialize<D: Deserializer<'de>>(self, de: D) -> Result<Self::Value, D::Error> {
        de.deserialize_any(self)
    }
}

impl<'de> Visitor<'de> for ChartSeed {
    type Value = Vec<String>;

    fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("a sequence of chart entries")
    }

    fn visit_unit<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(Vec::new())
    }

    fn visit_none<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(Vec::new())
    }

    fn visit_seq<A: SeqAccess<'de>>(self, mut seq: A) -> Result<Self::Value, A::Error> {
        let mut versions = Vec::new();
        while let Some(entry) = seq.next_element_seed(EntrySeed)? {
            // Null entries are dropped, as the controller's YAML decoder,
            // yaml.v3, drops them.
            let Some(version) = entry else { continue };
            if versions.len() == MAX_CHART_ENTRIES {
                return Err(de::Error::custom(format!(
                    "chart has more than {MAX_CHART_ENTRIES} entries"
                )));
            }
            versions.push(version);
        }
        Ok(versions)
    }
}

/// One entry: `None` when it is null, otherwise its version, or an empty
/// string when it has none.
struct EntrySeed;

impl<'de> DeserializeSeed<'de> for EntrySeed {
    type Value = Option<String>;

    fn deserialize<D: Deserializer<'de>>(self, de: D) -> Result<Self::Value, D::Error> {
        de.deserialize_any(self)
    }
}

impl<'de> Visitor<'de> for EntrySeed {
    type Value = Option<String>;

    fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("a chart entry")
    }

    fn visit_unit<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(None)
    }

    fn visit_none<E: de::Error>(self) -> Result<Self::Value, E> {
        Ok(None)
    }

    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self::Value, A::Error> {
        let mut version = None;
        while let Some(key) = map.next_key::<String>()? {
            if key == "version" {
                if version.is_some() {
                    return Err(de::Error::duplicate_field("version"));
                }
                version = Some(map.next_value::<Option<String>>()?.unwrap_or_default());
            } else {
                map.next_value::<IgnoredAny>()?;
            }
        }
        Ok(Some(version.unwrap_or_default()))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn versions(index: &str) -> Result<Vec<String>, String> {
        chart_versions(index.as_bytes(), "demo").map_err(|e| e.to_string())
    }

    #[test]
    fn written_by_helm_repo_index() {
        let index = r#"apiVersion: v1
entries:
  another:
  - name: another
    version: 9.9.9
  demo:
  - annotations:
      artifacthub.io/links: |
        - name: Chart Source
      demo:
        - version: 0.0.0
    apiVersion: v2
    name: demo
    version: 1.1.0
  - name: demo
    version: 1.0.0
generated: "2026-12-17T00:00:00Z"
"#;
        assert_eq!(versions(index).unwrap(), ["1.1.0", "1.0.0"]);
    }

    #[test]
    fn json() {
        let index = r#"{"serverInfo": {"entries": {"demo": [{"version": "0.0.0"}]}},
            "entries": {"another": [{"version": "9.9.9", "keywords": [[{}]]}],
            "demo": [{"version": "1.1.0"}, {"version": "1.0.0"}]}}"#;
        assert_eq!(versions(index).unwrap(), ["1.1.0", "1.0.0"]);
    }

    #[test]
    fn flow_style() {
        let index = "{entries: {demo: [{version: 1.0.0}, {version: 1.1.0}]}}";
        assert_eq!(versions(index).unwrap(), ["1.0.0", "1.1.0"]);
    }

    #[test]
    fn null_entries_and_versions() {
        let index = "entries:\n  demo:\n  -\n  - version:\n  - {}\n  - version: 1.0.0\n";
        assert_eq!(versions(index).unwrap(), ["", "", "1.0.0"]);
    }

    #[test]
    fn versions_are_kept_as_written() {
        let index = "entries:\n  demo:\n  - version: 1.0\n  - version: 01\n  - version: true\n";
        assert_eq!(versions(index).unwrap(), ["1.0", "01", "true"]);
    }

    #[test]
    fn chart_not_in_index() {
        assert!(
            versions("entries:\n  another:\n  - version: 1.0.0\n")
                .unwrap()
                .is_empty()
        );
        assert!(versions("entries:\n").unwrap().is_empty());
        assert!(versions("apiVersion: v1\n").unwrap().is_empty());
        assert!(versions("").unwrap().is_empty());
    }

    #[test]
    fn duplicates_of_keys_read_are_rejected() {
        assert!(versions("entries:\n  demo: []\n  demo: []\n").is_err());
        assert!(versions("entries: {}\nentries: {}\n").is_err());
        assert!(versions("entries:\n  demo:\n  - {version: 1, version: 2}\n").is_err());
    }

    #[test]
    fn duplicates_of_keys_skipped_are_accepted() {
        let index =
            "junk: {a: 1, a: 2}\nentries:\n  demo:\n  - {name: a, name: b, version: 1.0.0}\n";
        assert_eq!(versions(index).unwrap(), ["1.0.0"]);
    }

    #[test]
    fn aliases() {
        let index = "x: &v 1.0.0\nentries:\n  demo:\n  - version: *v\n";
        assert_eq!(versions(index).unwrap(), ["1.0.0"]);
    }

    #[test]
    fn too_many_entries() {
        let index = format!(
            "entries:\n  demo:\n{}",
            "  - {}\n".repeat(MAX_CHART_ENTRIES + 1)
        );
        assert!(
            versions(&index)
                .unwrap_err()
                .contains("more than 100000 entries")
        );
    }

    #[test]
    fn not_an_index() {
        assert!(versions("this isn't an index").is_err());
        assert!(versions("entries: [a, b]").is_err());
    }
}
