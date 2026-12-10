# Image Manager container image (requirements C2, D-6).
# The binary is a static Go build (CGO_ENABLED=0) made by `make image-manager-image`,
# so the image needs nothing but the binary and Buildah's signature policy.
FROM scratch
COPY policy.json /etc/containers/policy.json
COPY image-manager /usr/local/bin/image-manager
ENTRYPOINT ["/usr/local/bin/image-manager"]
