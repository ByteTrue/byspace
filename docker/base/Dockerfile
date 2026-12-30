FROM scratch
COPY --chmod=0555 byspace /usr/local/bin/byspace
COPY --chmod=0444 LICENSE /usr/share/doc/byspace/LICENSE
COPY --chmod=0444 ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chown=10001:10001 home/ /home/byspace/
USER 10001:10001
ENV HOME=/home/byspace BYSPACE_LISTEN=0.0.0.0:6867 BYSPACE_CONTAINER=true
WORKDIR /home/byspace
VOLUME ["/home/byspace"]
EXPOSE 6867
HEALTHCHECK --interval=10s --start-period=10s --timeout=4s CMD ["byspace","daemon","health"]
ENTRYPOINT ["/usr/local/bin/byspace"]
CMD ["daemon", "run"]
