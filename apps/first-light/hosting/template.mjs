// Prints the CloudFormation template of First Light's address: a bucket of files and CloudFront in front of it.
// The page has no server, no table and no key.
//   node hosting/template.mjs > template.json

// What the page may load: its own scripts, its own styles and its own pictures. Our tests read this line.
const POLICY = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";

const sub = (s) => ({ 'Fn::Sub': s });
const ref = (r) => ({ Ref: r });
const att = (r, a) => ({ 'Fn::GetAtt': [r, a] });
const alias = (Type) => ({
  Type: 'AWS::Route53::RecordSet',
  Properties: {
    HostedZoneId: ref('ZoneId'), Name: ref('Host'), Type,
    AliasTarget: { DNSName: att('Site', 'DomainName'), HostedZoneId: 'Z2FDTNDATAQYW2' }, // CloudFront's own zone
  },
});

const template = {
  Description: 'First Light: one minute, drawn and played by the device of whoever watches, served as files',
  Parameters: {
    Host: { Type: 'String' },
    ZoneId: { Type: 'String' },
    CertificateArn: { Type: 'String', Description: 'A certificate for Host in us-east-1, where CloudFront looks for it' },
  },
  Resources: {
    Files: {
      Type: 'AWS::S3::Bucket',
      Properties: {
        PublicAccessBlockConfiguration: { BlockPublicAcls: true, BlockPublicPolicy: true, IgnorePublicAcls: true, RestrictPublicBuckets: true },
      },
    },
    FilesPolicy: {
      Type: 'AWS::S3::BucketPolicy',
      Properties: {
        Bucket: ref('Files'),
        PolicyDocument: {
          Version: '2012-10-17',
          Statement: [{
            Effect: 'Allow', Principal: { Service: 'cloudfront.amazonaws.com' }, Action: 's3:GetObject', Resource: sub('${Files.Arn}/*'),
            Condition: { StringEquals: { 'AWS:SourceArn': sub('arn:aws:cloudfront::${AWS::AccountId}:distribution/${Site}') } },
          }],
        },
      },
    },
    FilesAccess: {
      Type: 'AWS::CloudFront::OriginAccessControl',
      Properties: {
        OriginAccessControlConfig: { Name: sub('${AWS::StackName}-files'), OriginAccessControlOriginType: 's3', SigningBehavior: 'always', SigningProtocol: 'sigv4' },
      },
    },
    PageHeaders: {
      Type: 'AWS::CloudFront::ResponseHeadersPolicy',
      Properties: {
        ResponseHeadersPolicyConfig: {
          Name: sub('${AWS::StackName}-page'),
          SecurityHeadersConfig: {
            ContentSecurityPolicy: { ContentSecurityPolicy: POLICY, Override: true },
            ContentTypeOptions: { Override: true },
            ReferrerPolicy: { ReferrerPolicy: 'strict-origin-when-cross-origin', Override: true },
            StrictTransportSecurity: { AccessControlMaxAgeSec: 31536000, Override: true },
          },
          CustomHeadersConfig: { Items: [{ Header: 'Permissions-Policy', Value: 'microphone=(), camera=(), geolocation=()', Override: true }] },
        },
      },
    },
    Site: {
      Type: 'AWS::CloudFront::Distribution',
      Properties: {
        DistributionConfig: {
          Enabled: true, Comment: ref('Host'), Aliases: [ref('Host')], DefaultRootObject: 'index.html',
          HttpVersion: 'http2and3', IPV6Enabled: true, PriceClass: 'PriceClass_100',
          ViewerCertificate: { AcmCertificateArn: ref('CertificateArn'), SslSupportMethod: 'sni-only', MinimumProtocolVersion: 'TLSv1.2_2021' },
          Origins: [
            { Id: 'files', DomainName: att('Files', 'RegionalDomainName'), OriginAccessControlId: ref('FilesAccess'), S3OriginConfig: { OriginAccessIdentity: '' } },
          ],
          DefaultCacheBehavior: {
            TargetOriginId: 'files', ViewerProtocolPolicy: 'redirect-to-https', Compress: true,
            CachePolicyId: '658327ea-f89d-4fab-a63d-7e88639e58f6', // AWS managed: CachingOptimized
            ResponseHeadersPolicyId: ref('PageHeaders'),
          },
        },
      },
    },
    RecordA: alias('A'),
    RecordAAAA: alias('AAAA'),
  },
  Outputs: {
    Files: { Value: ref('Files') },
    Site: { Value: ref('Site') },
  },
};

process.stdout.write(`${JSON.stringify(template, null, 1)}\n`);
