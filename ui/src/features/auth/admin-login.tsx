import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation } from '@tanstack/react-query';
import { Button, Input } from 'antd';
import { useForm } from 'react-hook-form';
import { z } from 'zod';

import { adminLogin } from '@ui/gen/api/v2/system/system';
import { zodValidators } from '@ui/utils/validators';

import { FieldContainer } from '../common/form/field-container';

import { useAuthContext } from './context/use-auth-context';
import { useLoginButtonProps } from './use-login-button-props';

const formSchema = z.object({
  password: zodValidators.requiredString
});

type Props = {
  // the page's main action, rather than an alternative to it
  primary?: boolean;
};

export const AdminLogin = ({ primary }: Props) => {
  const { login } = useAuthContext();
  const buttonProps = useLoginButtonProps(primary);
  const { mutate, isPending } = useMutation({
    mutationFn: (password: string) =>
      adminLogin({ headers: { Authorization: `Bearer ${password}` } }),
    onSuccess: (response) => {
      if (response.data?.idToken) {
        login(response.data.idToken);
      }
    }
  });

  const { control, handleSubmit } = useForm({
    defaultValues: {
      password: ''
    },
    resolver: zodResolver(formSchema)
  });

  const onSubmit = handleSubmit((values) => {
    mutate(values.password);
  });

  return (
    <form onSubmit={onSubmit}>
      <FieldContainer
        label='Admin password'
        name='password'
        control={control}
        formItemClassName='!mb-5'
      >
        {({ field }) => (
          <Input {...field} type='password' size='large' autoComplete='current-password' />
        )}
      </FieldContainer>
      <Button {...buttonProps} htmlType='submit' loading={isPending} size='large' block>
        Sign in
      </Button>
    </form>
  );
};
