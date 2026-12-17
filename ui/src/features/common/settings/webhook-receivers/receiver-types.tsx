import {
  faBitbucket,
  faDocker,
  faGithub,
  faGitlab,
  faMicrosoft,
  faRedhat
} from '@fortawesome/free-brands-svg-icons';
import { IconDefinition } from '@fortawesome/free-solid-svg-icons';
import { ReactNode } from 'react';

type WebhookReceiverSecretT = {
  dataKey: string;
  description?: ReactNode;
};

export type WebhookReceiverT = {
  key: string;
  label: string;
  icon?: IconDefinition;
  secrets: WebhookReceiverSecretT[];
  /**
   * Whether a new Secret must carry every key in `secrets` ('all', the default)
   * or at least one of them ('any').
   */
  secretsRequired?: 'all' | 'any';
};

// information manually ported from api/v1alpha1/project_config_types.go

const bitbucket: WebhookReceiverT = {
  key: 'bitbucket',
  label: 'Bitbucket',
  icon: faBitbucket,
  secrets: [
    {
      dataKey: 'secret',
      description: (
        <>
          The Secret's data map is expected to contain a `secret` key whose value is the shared
          secret used to authenticate the webhook requests sent by Bitbucket. For more information
          please refer to the{' '}
          <a
            href='https://support.atlassian.com/bitbucket-cloud/docs/manage-webhooks/'
            target='_blank'
          >
            Bitbucket documentation
          </a>
        </>
      )
    }
  ]
};

export const dockerhub: WebhookReceiverT = {
  key: 'dockerhub',
  label: 'Docker Hub',
  icon: faDocker,
  secrets: [
    {
      dataKey: 'secret',
      description: (
        <>
          The Secret's data map is expected to contain a `secret` key whose value does NOT need to
          be shared directly with Docker Hub when registering a webhook. It is used only by Kargo to
          create a complex, hard-to-guess URL, which implicitly serves as a shared secret. For more
          information about Docker Hub webhooks, please refer to the{' '}
          <a href='https://docs.docker.com/docker-hub/webhooks/' target='_blank'>
            Docker documentation
          </a>
        </>
      )
    }
  ]
};

const github: WebhookReceiverT = {
  key: 'github',
  label: 'GitHub / GitHub Enterprise',
  icon: faGithub,
  secrets: [
    {
      dataKey: 'secret',
      description: (
        <>
          The Secret's data map is expected to contain a `secret` key whose value is the shared
          secret used to authenticate the webhook requests sent by GitHub. For more information
          please refer to{' '}
          <a
            href='https://docs.github.com/en/webhooks/using-webhooks/validating-webhook-deliveries'
            target='_blank'
          >
            GitHub documentation
          </a>
        </>
      )
    }
  ]
};

const gitlab: WebhookReceiverT = {
  key: 'gitlab',
  label: 'GitLab',
  icon: faGitlab,
  secretsRequired: 'any',
  secrets: [
    {
      dataKey: 'signing-token',
      description: (
        <>
          The signing token GitLab generated for the webhook (it starts with `whsec_`). Kargo uses
          it to verify each request's signature. Requires GitLab 19.1 or later. For more
          information, please refer to the{' '}
          <a
            href='https://docs.gitlab.com/user/project/integrations/webhooks/#signing-tokens'
            target='_blank'
          >
            GitLab documentation
          </a>
        </>
      )
    },
    {
      dataKey: 'secret-token',
      description: (
        <>
          The secret token specified when registering the webhook in GitLab. Kargo compares it with
          each request's `X-Gitlab-Token` header. Provide a signing token, a secret token, or both;
          when both are provided, requests must pass both checks. For more information, please refer
          to the{' '}
          <a href='https://docs.gitlab.com/user/project/integrations/webhooks/' target='_blank'>
            GitLab documentation
          </a>
        </>
      )
    }
  ]
};

const quay: WebhookReceiverT = {
  key: 'quay',
  label: 'Quay',
  icon: faRedhat,
  secrets: [
    {
      dataKey: 'secret',
      description: (
        <>
          The Secret's data map is expected to contain a `secret` key whose value does NOT need to
          be shared directly with Quay when registering a webhook. It is used only by Kargo to
          create a complex, hard-to-guess URL, which implicitly serves as a shared secret. For more
          information about Quay webhooks, please refer to the{' '}
          <a href='https://docs.quay.io/guides/notifications.html' target='_blank'>
            Quay documentation
          </a>
        </>
      )
    }
  ]
};

const jfrog: WebhookReceiverT = {
  key: 'artifactory',
  label: 'JFrog Artifactory',
  secrets: [
    {
      dataKey: 'secret-token',
      description: (
        <>
          The Secret's data map is expected to contain a `secret-token` key whose value is the
          shared secret used to authenticate the webhook requests sent by JFrog Artifactory. For
          more information please refer to the{' '}
          <a
            href='https://jfrog.com/help/r/jfrog-platform-administration-documentation/webhooks'
            target='_blank'
          >
            JFrog Artifactory documentation
          </a>
        </>
      )
    }
  ]
};

const gitea: WebhookReceiverT = {
  key: 'gitea',
  label: 'Gitea',
  secrets: [
    {
      dataKey: 'secret',
      description: (
        <>
          The Secret's data map is expected to contain a `secret` key whose value is the shared
          secret used to authenticate the webhook requests sent by Gitea. For more information
          please refer to the{' '}
          <a href='https://docs.gitea.io/en-us/webhooks/' target='_blank'>
            Gitea documentation
          </a>
        </>
      )
    }
  ]
};

const azure: WebhookReceiverT = {
  key: 'azure',
  label: 'Azure',
  icon: faMicrosoft,
  secrets: [
    {
      dataKey: 'secret',
      description: (
        <>
          The Secret's data map is expected to contain a `secret` key whose value does NOT need to
          be shared directly with Azure when registering a webhook. It is used only by Kargo to
          create a complex, hard-to-guess URL, which implicitly serves as a shared secret. For more
          information about Azure webhooks, please refer to the Azure documentation <br />
          <a
            href='https://learn.microsoft.com/en-us/azure/container-registry/container-registry-repositories'
            target='_blank'
          >
            Azure Container Registry
          </a>
          <br />
          <a
            href='http://learn.microsoft.com/en-us/azure/devops/service-hooks/services/webhooks?view=azure-devops'
            target='_blank'
          >
            Azure DevOps
          </a>
        </>
      )
    }
  ]
};

export const webhookReceivers: WebhookReceiverT[] = [
  azure,
  bitbucket,
  dockerhub,
  gitea,
  github,
  gitlab,
  quay,
  jfrog
];
