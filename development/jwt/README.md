# JWT test issuer

Dev-only tooling for testing `auth_config.strategy = "jwt"` against a ClickHouse Cloud service with a custom JWT provider. Requires [uv](https://docs.astral.sh/uv/).

1. Generate a key pair. `private.pem` and `jwks.json` are gitignored.

   ```bash
   ./jwt_dev.py keygen
   ```

2. Host `jwks.json` at a public HTTPS URL, for example a public-read S3 object:

   ```bash
   aws s3 cp jwks.json "s3://$BUCKET/jwks.json" --content-type application/json
   ```

3. In the Cloud console, add a JWT provider to the service with:
   - Issuer: any string, e.g. `https://$BUCKET.s3.amazonaws.com`
   - Audience: any string, e.g. `clickhousedbops-dev`
   - JWKS URL: `https://$BUCKET.s3.amazonaws.com/jwks.json`

4. Mint a token with the same issuer and audience, and use it:

   ```bash
   export CLICKHOUSEDBOPS_JWT=$(./jwt_dev.py mint \
     --iss "https://$BUCKET.s3.amazonaws.com" --aud clickhousedbops-dev \
     --ttl 900 --grant "ALL ON *.* WITH GRANT OPTION")

   curl -H "Authorization: Bearer $CLICKHOUSEDBOPS_JWT" "https://<host>:8443/" \
     --data "select currentUser()"
   ```

The effective grants are the token's `clickhouse:grants` / `clickhouse:roles` claims, capped by the service's permission limit (the `default` user's privileges on Cloud).
