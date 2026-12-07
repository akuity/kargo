import {
  isArtifactChart,
  isArtifactGitCommit,
  isArtifactImage
} from '@ui/features/assemble-freight/artifact-type-guards';
import {
  getGitCommitURL,
  getImageSource
} from '@ui/features/freight-timeline/open-container-initiative-utils';
import { ArtifactReference, Chart, GitCommit, Image } from '@ui/gen/api/v2/models';

export type ArtifactDisplay = {
  // the version the tag shows, whole: the tag cuts it to fit (see splitVersion)
  value: string;
  // what hovering the tag shows
  title?: string;
  // where the tag links to; empty when nowhere
  url: string;
};

// getArtifactDisplay is what an artifact tag shows for an artifact: its
// version, the repository it came from on hover, and a link to its
// source where there is one.
export const getArtifactDisplay = (
  artifact: GitCommit | Chart | Image | ArtifactReference
): ArtifactDisplay => {
  if (isArtifactGitCommit(artifact)) {
    return {
      // prioritize semver; a raw commit hash goes by its first 7 characters
      value: artifact.tag || artifact.id?.slice(0, 7) || '',
      title: artifact.repoURL,
      url: getGitCommitURL(artifact.repoURL || '', artifact.id || '')
    };
  }

  if (isArtifactChart(artifact)) {
    return {
      value: artifact.version || '',
      title: `${artifact.repoURL}:${artifact.version}`,
      url: ''
    };
  }

  if (isArtifactImage(artifact)) {
    return {
      value: artifact.tag || '',
      title: `${artifact.repoURL}:${artifact.tag}`,
      url: (artifact.annotations && getImageSource(artifact.annotations)) || ''
    };
  }

  return { value: artifact.version || '', url: '' };
};

// The characters at the end of a version that its tag keeps when there is no
// room for all of it: they tell one build or SHA from the next as much as the
// start does.
const VERSION_TAIL_LENGTH = 6;

// splitVersion splits a version for its tag to cut in the middle: the head
// gives way to an ellipsis when the tag runs out of room, and the tail always
// shows. A version too short to need it is left whole.
export const splitVersion = (version: string) =>
  version.length > VERSION_TAIL_LENGTH * 2
    ? { head: version.slice(0, -VERSION_TAIL_LENGTH), tail: version.slice(-VERSION_TAIL_LENGTH) }
    : { head: version, tail: '' };
