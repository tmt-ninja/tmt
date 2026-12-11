// Public known answers copied from contracts/vectors/ed25519-829.jsonl.
// Group A and answer R indices preserve every frozen mixed-Ai-Rj native-policy row.
// client.test.ts checks exact corpus correspondence; no runtime fixture or network access.
// RFC 8032 section 7.1 TEST 1 and RFC 7748 section 6.1: published test keys that hold no secret. The
// capability probe uses them instead of fresh keys, so a browser's answer never depends on which
// random key it drew (#7504). The signer's public key is the mixed-policy key below.
export const probeSigner = {
  pkcs8:
    '302e020100300506032b657004220420' +
    '9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60',
  publicKey: 'd75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a',
};
export const probeAgreement = {
  pkcs8:
    '302e020100300506032b656e04220420' +
    '77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a',
  peerPublic: 'de9edb7d7b7dc1b4d35b61c2ece435373f8343c85b78674dadfc7e146f882b4f',
  shared: '4a5d9d5ba4ce2de1728e3bf480350f25e07e21c947d19e3376f09b3c1e161742',
};
export const mixedMessage =
  '746d742d636f6c6162207075626c696320412f522f5320646966666572656e7469616c2066697874757265';
export const mixedPolicy = [
  {
    publicKey: 'd75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c21bccd11b0de9d17f50a183222fef7766ee7229cfeed517f25b0de6ee7826bf01',
        true,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf30845a33a5b9b154c5a59d4f16f7d73debd6ce99597607e6e2bfd47621adb217590e',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d1d3035a1987a38240dd768a1f476d192902d393f00b2d17bb4f61929a3ed6d700',
        false,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85d23479a4a72c3bf65dbc984242ffa844e28a3ccaf09a4c09c277d50efb8562f0a',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83d25c1f7e3ee0fa79714ab293feaf64a287c8634867eb2abf8df18015b46b54403',
        false,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7b32702e9d05be717c528b02f62accffbce5120ae0950149618f610c1b7b8cfe05',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2e58735dbcf764649868a4f411b78678467dec62d5e751dfb55d45f7049bc4d002',
        false,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a2d725f2e05d8fb6abb4b4a8f6c9b2cc0c0c0fe44781baf59baeb08f25c1222500',
        false,
      ],
    ],
  },
  {
    publicKey: '9158312a9a8d6e3b34c891d6d61444f8b8211c5117ebad15bdb0bd68b07e0245',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c27505ddc136f239d261ab74b4393efd1142947ee24cce7206ab4b9e4e86e33c09',
        false,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf3084873d500c4edfe8efbca50f9b0945802e40bcd2d88c8fbc8d56353aae91c7af0e',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d1d0d559b8bf09544e61817d1c82cf7942e0b67b96e543f75ef26c7f73a857d703',
        false,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85dddaea16b6fa52c7743b95d60ce9533934769a52e46292d9103d3269c928bd80f',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83d72ab57d90d7847524225b3d67da296056d62e62ab56e0c2e99b0ab934edfdd0e',
        true,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7b2b5b9ec4d505982b0bc1378b65c21b1c8ff3f7ffee04b8a6bea6960ff646e404',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2e8fc952f735525c09bc3ae28aeff0236bd5f199f0b2c7d5f6bcf77f8eed86f201',
        false,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a2d53edb9632e4bec40a57e57cfbcce8b24f0b779321d0ea4e3787466d9cd0ea06',
        false,
      ],
    ],
  },
  {
    publicKey: 'ad38a8f0b22ab7ca46ecee7bbef12b5f336c182652fac34392f859dbd9666a7d',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c20b5e637e083ca9599e4e812233d629bb18896fe1892e3c04d7c64a0368a7b602',
        false,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf3084da5d369284e4f54ea19c8f5a4c2507f92e7128bce034fbdcfce82a44fbc43205',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d104591f34d884f168e20aed96aea07a14298af605beb4b93814848a074b7e950c',
        false,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85d21c388a2fc91f06b83309ac6e3c16791e3fac8b78db184328065f98d0056a009',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83ddb2fb7b0db5290e36717b8066af15c3708f644bb11db37b9ed8e14036efcec05',
        false,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7b484fd03632e498fe4e2aafa82119f056dc6a462ea8407f57da779af358da4e04',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2ee1d0a594ca4402de0719ca0ad5684e41ba65f7bd71e6706f36cb86babda6d001',
        false,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a232de7eacb95f6f70df60e067e25d27075f217dd8032a9bcec187f0d996730a08',
        false,
      ],
    ],
  },
  {
    publicKey: '3b5b475c4b82dd1572799fc546f4c6c03e478c6654aa4c7f945b347ea32af60d',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c268c3309b5071e7cc1d5a7ca8bce6e82247e5113df890223c570a3b2c2319790c',
        false,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf30840a105b758014bdd226c2785748ce61eb28a3bdcae95f48d4e9691d74de088d00',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d160d6daf1a9086667ca7eae98257db218c2f193fa16f3cc06ab30aa19a659db04',
        true,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85db590387fea0faf3af3c6770073bc558682ad3a9194f2467aa030e5eee7c86a04',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83d3513c1786aad6938a153dd6fa69b13aadd122f3cf0b8820c982241a2cfa2480c',
        true,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7bc80bffcf778d566019564b57a2307ea6693899dbede58e97c42f101436058800',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2ee5635caa1a8a4a59523e0070ca650dce6574a07c2748a6cbe14d31a5490c1d02',
        false,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a204836e774fcff192618905d3a86d5ceb401dc76add2cb555690600a6f0ef9a0c',
        true,
      ],
    ],
  },
  {
    publicKey: '16a567fe7d4ef5482ab4012c369bf8c5f11e8d0c2559dcda50fde59708f8aee5',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c29b2b6802feeb9a593b21071dd33e817cdf425d02584f8fe24d63ee199adfd503',
        false,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf3084e2c463fb8b688723e59571f6bf409624f55b14427e4a68457fa275a0b4d07a0d',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d18def866d31966c8e598d6ed33cecd6fe4bd5dde8874a238419471e2efff4840d',
        false,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85d8d8fbb1cf2c548a3ff1ffa3cac84dc21f5a34dcea438ef498fdfa8b1cab9dd03',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83dd17df09162e38d55ad3e42fe2973a221da8d7b469b503c3f7231c1049270d80a',
        true,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7b92291be5a2f77ab5b0be78eedcc8d0335ea4c0b3581f83809fcd7ff955977709',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2e4aef09fba09fc691c0a43290c3c36b631405d417edf4f369c7ae382c521ffa09',
        false,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a2abe4fbc96a4db8a25a3269bc7690d3264f2f3aabed2ff92a9a3ccc2807f29c00',
        false,
      ],
    ],
  },
  {
    publicKey: '5ca7ced5657291c4cb376e2929ebbb0747dee3aee81452ea424f42974f81fdba',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c240633d2e3791283568aad561a539c86d5b5b6c9604ac767b1be57c4bfdf35f0a',
        false,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf308470683f0a83726c8f0b75c11bffb4321ce6b47104e73a6e9dacc2947cdfbdb003',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d18ca135d21c11dab0e231746364b91384b895485d28357628790fdb48a516b50e',
        false,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85d9cc78fe152650bb27bdf7c82cad9332303c374066db53d5797b9e12660a82f0d',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83de3efacb94e05d6bb64ca6a18913af8400f628cff6795a327d804531e7d2eaf03',
        false,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7b3479215ecd979f79a310ba75f3c5850256dbd789341920e1ab31f4ef2c12df0c',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2e501091f924fb93a25e9a6116ad5267d71f7152c6a0878fc9ff67e9df2020b404',
        false,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a2c62279d84e4b13ac39d46eb76b5f97f3290f37fd5aec7c53977023c82cc5f60b',
        false,
      ],
    ],
  },
  {
    publicKey: '40c7570f4dd54835b9131184410ed4a0cc93e7d9ad053cbc6d07a62426999582',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c21fa76cbb127ce558a76042a8cb1a04ab808f78cbe0df1022f5238b275df58506',
        true,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf3084479ab1351d461ca3f82194899f44f7ec70b0cc3048f6d9e12fd559bc2dd69d0b',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d1365aa87dc0354c5961261eec18fbdf3d38e36168cba03988bb26095bc6503d03',
        false,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85d648a18703c7d33c0b8977e2109708b598e92ce0a53421b244dbd1a441fbd5c03',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83d3b524d6930acc55b1372031a9613b558ffc2a4d771a65143b79f04b2f480f50e',
        false,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7b43bde1326a1b7b1dc7d3dd1c420db301b4d3e183187482b87a8413696b106f04',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2eafbeca1fe7cf207080e8fe0aee4b0883611c0c6155b7aa6ec7314c9f68385205',
        true,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a2f6f4d2f940cf661d9f7760078d0f3c223af51e5c87ad416015ba27a49f87cf01',
        false,
      ],
    ],
  },
  {
    publicKey: 'b2a4b8a3b47d22ea8d86603ab90b393fc1b87399ab55b3806ba4cb815cd509f2',
    answers: [
      [
        'ce1a32994e835c193e2bf33909f44373ae2cf94ddef0fd922035c483670637c25e57d9f8a89cfa0bbe70a1efbf181fde725d00a855b1e9db9da2d9531fa71d0d',
        false,
      ],
      [
        '3725c0966f2712e64fe83e20218ba5a7fa7c7cd54e900c7c0848aefd7faf30845d9b2c07bc30fd96f05ab85646bf68aa115f9fdba6e7a2ee41f82c9158f7d50c',
        false,
      ],
      [
        'e5d416a6b0321b05cc5473de1e2d274a053c3f0a02e633da163a30b112db64d1756aa6190a0df70ecb990ec3ef178c4d8a721071a97190670126ed1b0818c303',
        false,
      ],
      [
        '4649fbbf68c162d1d94e2f3c5698be66de4ed984501c27d8ed7ec147a070d85de9f593849a4a9f01acd4f8c524a2c46a83a9ab076a2ee792a2895b816af9720d',
        false,
      ],
      [
        '1fe5cd66b17ca3e6c1d40cc6f60bbc8c51d306b2210f026ddfca3b7c98f9c83d0fabc05f3b872e86a329aa86ec0fcc1dd4a617f6b1c48385a5f0034b25561f00',
        false,
      ],
      [
        'b6da3f6990d8ed19b017c1dfde745a580583832ab16ff383f7b751028050cf7b7304e13059dee837edaa9a3a84aad7eba78766edad6adffe1a678ed55fa53e01',
        false,
      ],
      [
        '082be9594fcde4fa33ab8c21e1d2d8b5fac3c0f5fd19cc25e9c5cf4eed249b2e58c71130a0c0952806345446dbc5a5b835d986971ffc544cb68818cb7b4f0605',
        false,
      ],
      [
        'a7b60440973e9d2e26b1d0c3a967419921b1267bafe3d82712813eb85f8f27a2d2095d31a1ced574e4504f5607b8095435ce081002a9db9556c1dc3e2a68e50b',
        false,
      ],
    ],
  },
] as const;
