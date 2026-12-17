import { GitCommit } from '@ui/gen/api/v2/models';

export const CommitInfo = ({ commit }: { commit: GitCommit }) => (
  // Labels take only the width they need so long values (repo URL, author email) get the rest.
  <div className='grid grid-cols-[auto_minmax(0,1fr)] gap-x-2 break-words'>
    <div>Repo:</div>
    <div>
      <a href={commit.repoURL}>{commit.repoURL}</a>
    </div>
    {commit.subscriptionName && (
      <>
        <div>Subscription:</div>
        <div>{commit.subscriptionName}</div>
      </>
    )}
    {commit.branch ? (
      <>
        <div>Branch:</div>
        <div>{commit.branch}</div>
      </>
    ) : commit.tag ? (
      <>
        <div>Tag:</div>
        <div>{commit.tag}</div>
      </>
    ) : null}
    {commit.author && (
      <>
        <div>Author:</div>
        <div>{commit.author}</div>
      </>
    )}
    {commit.message && (
      <>
        <div>Message:</div>
        <div>{commit.message}</div>
      </>
    )}
  </div>
);
