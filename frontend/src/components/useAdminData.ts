import { useEffect, useState } from 'react';
import { useSession } from '../context/Session';

export function useAdminData<T>(path: `/${string}`) {
  const { protectedRequest } = useSession();
  const [data, setData] = useState<T>();
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    protectedRequest<T>(path, { signal: controller.signal })
      .then((result) => { if (!controller.signal.aborted) setData(result); })
      .catch((error: Error) => { if (!controller.signal.aborted) setError(error.message); });
    return () => controller.abort();
  }, [path, attempt]);

  function retry() {
    setError('');
    setAttempt((value) => value + 1);
  }
  return { data, setData, error, retry };
}
