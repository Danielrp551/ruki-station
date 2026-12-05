package remote

import (
	"context"
	"net/http"
)

// PlantS3 stores data under key in s's bucket with no condition and no
// check of the key, as someone writing to the bucket behind the remote's
// back would. For tests of a real bucket only.
func PlantS3(ctx context.Context, s *S3, key string, data []byte) error {
	return s.do(ctx, "plant", http.MethodPut, s.prefix+key, nil, nil, bytesPayload(data), func(r *http.Response) error {
		if r.StatusCode != http.StatusOK {
			return answerError("plant", key, r)
		}
		return nil
	})
}
